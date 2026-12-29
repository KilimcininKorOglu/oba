package consensus

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"math/rand/v2"
	"os"
	"sync"
	"sync/atomic"
	"time"
)

// Errors of a request to a node.
var (
	// ErrStopped means that the node does not run.
	ErrStopped = errors.New("consensus: the node is stopped")
	// ErrUnknown means that the node lost its leadership while a command waited.
	// The command can still be applied or not.
	ErrUnknown = errors.New("consensus: the result of the command is not known")
)

const (
	maxMessageBytes = 1 << 20
	maxInFlight     = 64
	maxApplyBytes   = 1 << 20
	maxLogBytes     = 64 << 20
	eventQueue      = 1024
)

// Config describes a node.
type Config struct {
	ID        uint64
	LogPath   string
	Machine   StateMachine
	Transport Transport
	Logger    Logger

	// Bootstrap are the first members of a new cluster. All of them must start
	// with the same list. It counts only when the node has no log and no data. A
	// node that joins a cluster has none.
	Bootstrap Members

	// Heartbeat is the time between two signs of the leader. An election starts
	// after 10 to 20 times of it without a sign.
	Heartbeat time.Duration

	// SnapshotInterval is the number of entries after which the log gets shorter.
	SnapshotInterval uint64
}

// NodeStatus is the state of a node for its users.
type NodeStatus struct {
	Status
	Applied uint64

	// Ready is true on a leader that applied all entries of earlier leaders. Only
	// then its data shows every confirmed change.
	Ready bool

	// Current is true while the data of this node is good for reading: it follows a
	// leader and applied what the leader confirmed a moment ago. A new member is not
	// current before it has the data.
	Current bool
}

type waiter struct {
	term   uint64
	result chan<- outcome
}

type outcome struct {
	value any
	err   error
}

// Node runs a Core with a clock, a disk and a network. One goroutine, the loop,
// owns the core and the log file. Another one, the worker, uses the state
// machine, so that a large change does not stop the heartbeats.
type Node struct {
	config Config
	core   *Core
	log    *LogFile

	events chan func()
	status atomic.Pointer[NodeStatus]

	// The loop owns these fields.
	applied  uint64
	currency currency
	waiting  map[uint64]waiter          // Commands by index
	reaching map[chan<- struct{}]uint64 // Callers that wait for an applied index
	tasks    []func() func()            // Work for the worker; the result runs in the loop
	working  bool
	shrinks  bool // A task that shortens the log waits.

	worker chan func() func()
	ctx    context.Context
	cancel context.CancelFunc
	wg     sync.WaitGroup
	ended  chan struct{}
	err    error // Valid after ended is closed

	receiving sync.Mutex
}

// Start starts a node from its log and its data.
func Start(config Config) (*Node, error) {
	log, core, applied, err := open(&config)
	if err != nil {
		return nil, err
	}
	ctx, cancel := context.WithCancel(context.Background())
	n := &Node{
		config:   config,
		core:     core,
		log:      log,
		applied:  applied,
		events:   make(chan func(), eventQueue),
		waiting:  make(map[uint64]waiter),
		reaching: make(map[chan<- struct{}]uint64),
		worker:   make(chan func() func()),
		ctx:      ctx,
		cancel:   cancel,
		ended:    make(chan struct{}),
	}
	n.publish()
	n.wg.Go(n.runWorker)
	go n.run()
	return n, nil
}

// open reads the log and the data and checks that they fit.
func open(config *Config) (*LogFile, *Core, uint64, error) {
	applied, members, err := config.Machine.State()
	if err != nil {
		return nil, nil, 0, err
	}
	log, stored, err := OpenLog(config.LogPath)
	if errors.Is(err, os.ErrNotExist) {
		log, stored, err = createLog(config, applied)
	}
	if err != nil {
		return nil, nil, 0, err
	}
	stored.Applied, stored.AppliedMembers = applied, members
	core, err := NewCore(Options{
		ID:              config.ID,
		ElectionTicks:   10,
		HeartbeatTicks:  1,
		MaxMessageBytes: maxMessageBytes,
		MaxInFlight:     maxInFlight,
		Rand:            rand.New(rand.NewPCG(rand.Uint64(), rand.Uint64())), // #nosec G404 -- spreads the elections, no secret
	}, stored)
	if err == nil && core.log.base != stored.Base {
		err = log.Replace(core.Disk())
	}
	if err != nil {
		return nil, nil, 0, errors.Join(err, log.Close())
	}
	return log, core, applied.Index, nil
}

// createLog creates the log of a node that starts for the first time. The first
// entry holds the members, so that all data of the cluster comes from the log.
func createLog(config *Config, applied Position) (*LogFile, *Stored, error) {
	if applied != (Position{}) {
		// Without its log the node does not know its vote and what it confirmed.
		return nil, nil, fmt.Errorf("consensus: the data is at entry %d, but the log %s is missing", applied.Index, config.LogPath)
	}
	stored := &Stored{}
	if len(config.Bootstrap) > 0 {
		var members Members
		for _, member := range config.Bootstrap {
			members = members.with(member)
		}
		data, err := json.Marshal(members)
		if err != nil {
			return nil, nil, err
		}
		stored.HardState.Term = 1
		stored.Entries = []Entry{{Index: 1, Term: 1, Kind: EntryMembers, Data: data}}
	}
	log, err := CreateLog(config.LogPath, stored)
	return log, stored, err
}

// Status returns the present state of the node.
func (n *Node) Status() NodeStatus { return *n.status.Load() }

func (n *Node) publish() {
	status := NodeStatus{Status: n.core.Status(), Applied: n.applied}
	status.Ready = status.Role == Leader && n.applied >= n.core.first
	following := status.Role == Follower && status.Leader != 0
	n.currency.update(following, n.applied, n.core.leaderCommit, n.core.options.ElectionTicks)
	status.Current = status.Ready || n.currency.current
	n.status.Store(&status)
}

// Done is closed when the node does not run any more.
func (n *Node) Done() <-chan struct{} { return n.ended }

// Stop stops the node. It returns the error that stopped the node before.
func (n *Node) Stop() error {
	n.cancel()
	<-n.ended
	return n.err
}

func (n *Node) run() {
	ticker := time.NewTicker(n.config.Heartbeat)
	defer ticker.Stop()
	var err error
	for err == nil && n.ctx.Err() == nil {
		select {
		case <-n.ctx.Done():
		case <-ticker.C:
			n.core.Tick()
			n.currency.tick()
			n.promote()
		case event := <-n.events:
			event()
			for range len(n.events) { // One sync serves all events that wait.
				(<-n.events)()
			}
		}
		err = n.work()
	}
	n.end(err)
}

// end releases everything after the loop.
func (n *Node) end(err error) {
	n.cancel()
	for _, w := range n.waiting {
		w.result <- outcome{err: ErrUnknown}
	}
	n.wg.Wait()
	n.err = errors.Join(err, n.log.Close())
	close(n.ended)
	if err != nil {
		n.config.Logger.Error("consensus node stopped", "error", err)
	}
}

// fail stops the loop with an error. Only the loop calls it.
func (n *Node) fail(err error) {
	if n.log.failed == nil {
		n.log.failed = err // The next work ends the loop with it.
	}
}

// work does what the core asks for until it asks for nothing more.
func (n *Node) work() error {
	for {
		work := n.core.Take()
		if work.Empty() {
			break
		}
		early := work.HardState == nil // Other nodes can store entries at the same time.
		if early {
			n.send(work.Messages, true)
		}
		if err := n.log.Append(&work); err != nil {
			return err
		}
		if !early {
			n.send(work.Messages, true)
		}
		n.send(work.Messages, false)
		n.core.Stored()
	}
	if n.core.role != Leader {
		n.loseWaiting()
	}
	n.shrink()
	n.assign()
	n.publish()
	return n.log.failed
}

// send sends the messages with new entries, or all others.
func (n *Node) send(messages []Message, entries bool) {
	for _, m := range messages {
		if (m.Kind == MsgAppend) != entries {
			continue
		}
		to, exists := n.core.log.current().members.Find(m.To)
		if !exists {
			to = Member{ID: m.To}
		}
		if m.Kind == MsgSnapshot {
			n.sendSnapshot(to, m)
			continue
		}
		n.config.Transport.Send(to, m)
	}
}

// loseWaiting ends the waiting commands after the node lost its leadership.
func (n *Node) loseWaiting() {
	for index, w := range n.waiting {
		w.result <- outcome{err: ErrUnknown}
		delete(n.waiting, index)
	}
}

// promote gives members their vote as soon as they have the data.
func (n *Node) promote() {
	if n.core.role != Leader {
		return
	}
	for _, member := range n.core.log.current().members {
		if !member.Learner {
			continue
		}
		_, err := n.core.Promote(member.ID)
		if err == nil {
			n.config.Logger.Info("cluster member has caught up and votes now", "member", member.ID)
			return
		}
		if !errors.Is(err, ErrNotCaughtUp) && !errors.Is(err, ErrChangePending) && !errors.Is(err, ErrTransferring) {
			n.config.Logger.Warn("cluster member cannot get its vote", "member", member.ID, "error", err)
		}
	}
}

// post hands a function to the loop. It returns false when the node stops.
func (n *Node) post(event func()) bool {
	if n.ctx.Err() != nil {
		return false
	}
	select {
	case n.events <- event:
		return true
	case <-n.ctx.Done():
		return false
	}
}

// Receive takes a message of another node. When the node is too busy, it drops
// the message, and the sender repeats it later.
func (n *Node) Receive(m Message) {
	select {
	case n.events <- func() { n.core.Step(m) }:
	default:
	}
}

// Propose orders a command and waits until this node applied it. It returns the
// result of the state machine and the index of the command.
//
// The term is the one in which the caller checked the command. When another
// leader ruled since then, the check can be wrong, and Propose returns
// ErrNotLeader. The command has no effect then.
func (n *Node) Propose(ctx context.Context, term uint64, command []byte) (any, uint64, error) {
	return n.order(ctx, func() (Position, error) {
		if n.core.hard.Term != term {
			return Position{}, ErrNotLeader
		}
		return n.core.Propose(command)
	})
}

// AddMember adds a member. It gets the data first and later its vote.
func (n *Node) AddMember(ctx context.Context, id uint64, addr string) error {
	_, _, err := n.order(ctx, func() (Position, error) { return n.core.AddLearner(id, addr) })
	return err
}

// SetAddress changes the address of a member.
func (n *Node) SetAddress(ctx context.Context, id uint64, addr string) error {
	_, _, err := n.order(ctx, func() (Position, error) { return n.core.SetAddress(id, addr) })
	return err
}

// RemoveMember removes a member. A leader cannot remove itself: it hands over
// and returns ErrNotLeader, and the caller asks the new leader.
func (n *Node) RemoveMember(ctx context.Context, id uint64) error {
	_, _, err := n.order(ctx, func() (Position, error) {
		if id == n.config.ID && n.core.role == Leader {
			return Position{}, n.handOver()
		}
		return n.core.Remove(id)
	})
	return err
}

// handOver starts a transfer to the member that has the most entries. No member
// counts as active right after checkQuorum. The caller then tries again, as it
// does after a transfer.
func (n *Node) handOver() error {
	var next, match uint64
	voters := 0
	for id, peer := range n.core.peers {
		if !n.core.log.current().members.isVoter(id) {
			continue
		}
		voters++
		if peer.active && peer.match >= match {
			next, match = id, peer.match
		}
	}
	switch {
	case voters == 0:
		return fmt.Errorf("%w: no other member can take over", ErrInvalidChange)
	case next == 0:
		return ErrNotLeader
	}
	if err := n.core.Transfer(next); err != nil {
		return err
	}
	return ErrNotLeader
}

// order runs propose in the loop and waits for the result of its entry.
func (n *Node) order(ctx context.Context, propose func() (Position, error)) (any, uint64, error) {
	result := make(chan outcome, 1)
	var position Position // The loop writes it before it sends the result.
	posted := n.post(func() {
		if ctx.Err() != nil {
			result <- outcome{err: ErrNotLeader} // Nobody waits any more.
			return
		}
		p, err := propose()
		if err != nil {
			result <- outcome{err: err}
			return
		}
		position = p
		n.waiting[p.Index] = waiter{term: p.Term, result: result}
	})
	if !posted {
		return nil, 0, ErrStopped
	}
	select {
	case o := <-result:
		return o.value, position.Index, o.err
	case <-ctx.Done():
		return nil, 0, fmt.Errorf("%w: %w", ErrUnknown, ctx.Err())
	case <-n.ended:
		return nil, 0, ErrUnknown
	}
}

// WaitApplied waits until this node applied the entry at index.
func (n *Node) WaitApplied(ctx context.Context, index uint64) error {
	reached := make(chan struct{})
	if !n.post(func() {
		if n.applied >= index {
			close(reached)
			return
		}
		n.reaching[reached] = index
	}) {
		return ErrStopped
	}
	select {
	case <-reached:
		return nil
	case <-ctx.Done():
		n.post(func() { delete(n.reaching, reached) })
		return ctx.Err()
	case <-n.ended:
		return ErrStopped
	}
}
