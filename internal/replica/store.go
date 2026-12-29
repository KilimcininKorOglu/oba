package replica

import (
	"context"
	"errors"
	"fmt"
	"path/filepath"
	"sync"
	"sync/atomic"
	"time"

	"github.com/KilimcininKorOglu/oba/internal/consensus"
	"github.com/KilimcininKorOglu/oba/internal/storage"
	"github.com/KilimcininKorOglu/oba/internal/storage/engine"
)

// leaderTimeout is how long a write waits for a leader.
const leaderTimeout = 10 * time.Second

var (
	// ErrUnavailable means that no leader took the write. It has no effect.
	ErrUnavailable = errors.New("replica: no leader takes writes now")

	// ErrUnknown means that the result of a write is not known. It can still
	// take effect.
	ErrUnknown = errors.New("replica: the result of the write is not known")

	// ErrReplyTooLarge means that a write had a reply above MaxReplySize. It has no
	// effect.
	ErrReplyTooLarge = errors.New("replica: the reply is too large")
)

// outcome is what the sender of a request gets besides an error.
type outcome struct {
	index uint64 // The log position that shows the change
	reply []byte // See Answered.
}

// Store is the way of all writes to the database. A change of a client goes
// through Submit, which reaches the leader from every server. Write and WriteTree
// are for the work of the server itself and wait until this server leads.
type Store struct {
	*Machine
	node     *consensus.Node
	locks    *locks
	logger   consensus.Logger
	identity *identity

	network network // nil without a cluster port
	address string  // The address of this server in the cluster

	accepting  atomic.Bool // see AcceptRequests
	servicesMu sync.RWMutex
	services   map[string]Service
	answerers  map[string]Answerer

	ctx    context.Context
	cancel context.CancelFunc
	keeper sync.WaitGroup
	close  func() error
}

var _ Writer = (*Store)(nil)

// Open starts the node of a database. The configuration needs no machine.
func Open(db *engine.ObaDB, listener Listener, config consensus.Config) (*Store, error) {
	return start(db, listener, config, nil)
}

// start starts the node. Connect returns its network when the configuration has
// none.
func start(db *engine.ObaDB, listener Listener, config consensus.Config, connect func(*Store) (consensus.Transport, error)) (*Store, error) {
	machine, err := NewMachine(db, listener)
	if err != nil {
		return nil, err
	}
	s := &Store{Machine: machine, locks: newLocks(), logger: config.Logger, answerers: map[string]Answerer{}}
	s.services = map[string]Service{membersKind: {Run: s.changeMembers, Errors: []error{ErrMemberRefused}}}
	if s.identity, err = openIdentity(machine, filepath.Dir(config.LogPath), config.ID); err != nil {
		return nil, err
	}
	config.Machine = machine
	if connect != nil {
		if config.Transport, err = connect(s); err != nil {
			return nil, err
		}
	}
	if s.node, err = consensus.Start(config); err != nil {
		return nil, errors.Join(err, s.closeNetwork())
	}
	s.ctx, s.cancel = context.WithCancel(context.Background())
	s.close = sync.OnceValue(func() error {
		s.cancel()
		err := errors.Join(s.node.Stop(), s.closeNetwork())
		s.keeper.Wait()
		return err
	})
	return s, nil
}

func (s *Store) closeNetwork() error {
	if s.network == nil {
		return nil
	}
	return s.network.Close()
}

// Status is the state of a server in its cluster.
type Status = consensus.NodeStatus

// Status returns the present state. A server whose node stopped knows no leader.
func (s *Store) Status() Status {
	status := s.node.Status()
	select {
	case <-s.node.Done():
		status.Role, status.Leader, status.Ready, status.Current = consensus.Follower, 0, false, false
	default:
	}
	return status
}

// SoleServer returns the ID of this server while it is the only member, and 0 in
// a cluster.
func (s *Store) SoleServer() uint64 {
	status := s.node.Status()
	if len(status.Members) == 1 && status.Members[0].ID == status.ID {
		return status.ID
	}
	return 0
}

// Data returns the database for reading.
func (s *Store) Data() storage.Reader { return s.db }

// Done is closed when the node stopped, after Close or by itself. A node stops by
// itself when it can no longer keep its data, for example with a full disk. Close
// then returns the reason.
func (s *Store) Done() <-chan struct{} { return s.node.Done() }

// Close stops the node and its network. The caller closes the database after it.
func (s *Store) Close() error { return s.close() }

// Write implements Writer.
func (s *Store) Write(ctx context.Context, name string, build func() (Operation, error)) error {
	return s.writeOwn(ctx, s.locks.one(name), build)
}

// WriteTree implements Writer.
func (s *Store) WriteTree(ctx context.Context, build func() (Operation, error)) error {
	return s.writeOwn(ctx, s.locks.all(), build)
}

func (s *Store) writeOwn(ctx context.Context, unlock func(), build func() (Operation, error)) error {
	id, err := newRequestID()
	if err != nil {
		unlock()
		return err
	}
	_, err = s.order(id, unlock, func() (uint64, error) { return s.leaderTerm(ctx) }, build)
	return err
}

// order puts a command with the ID into the log and returns its position. It
// releases the lock only when the fate of the command is known. A command that
// was applied before gives its first result and reply.
func (s *Store) order(id RequestID, unlock func(), leaderTerm func() (uint64, error), build func() (Operation, error)) (outcome, error) {
	defer unlock()
	term, err := leaderTerm()
	if err != nil {
		return outcome{}, err
	}
	if answer, known := s.results.find(id); known {
		return outcome{index: answer.index, reply: answer.reply}, answer.result.Err()
	}
	operation, err := build()
	if err != nil {
		return outcome{}, err
	}
	if answered, ok := operation.(Answered); ok && len(answered.Reply) > MaxReplySize {
		return outcome{}, fmt.Errorf("%w: %d bytes, limit %d", ErrReplyTooLarge, len(answered.Reply), MaxReplySize)
	}
	command := Command{ID: id, Operation: operation}
	result, index, err := s.node.Propose(context.Background(), term, command.Encode())
	switch {
	case errors.Is(err, consensus.ErrUnknown):
		return outcome{}, fmt.Errorf("%w: %w", ErrUnknown, err)
	case err != nil:
		return outcome{}, fmt.Errorf("%w: %w", ErrUnavailable, err)
	}
	refusal, ok := result.(Refusal)
	if !ok {
		return outcome{index: index}, fmt.Errorf("replica: unexpected result %v of a command", result)
	}
	// The log can hold an earlier attempt of the same request. Only that one had an
	// effect, so its reply counts and not the one of this attempt.
	answer, _ := s.results.find(id)
	return outcome{index: index, reply: answer.reply}, refusal.Err()
}

// leaderTerm waits until this server is a leader that knows every confirmed
// change, and returns its term. The term must come before the check of a change:
// when another leader ruled since then, the command is refused.
func (s *Store) leaderTerm(ctx context.Context) (uint64, error) {
	ctx, cancel := context.WithTimeout(ctx, leaderTimeout)
	defer cancel()
	ticker := time.NewTicker(10 * time.Millisecond)
	defer ticker.Stop()
	for {
		if status := s.node.Status(); status.Ready {
			return status.Term, nil
		}
		select {
		case <-ticker.C:
		case <-s.node.Done():
			return 0, fmt.Errorf("%w: %w", ErrUnavailable, consensus.ErrStopped)
		case <-ctx.Done():
			return 0, fmt.Errorf("%w: %w", ErrUnavailable, ctx.Err())
		}
	}
}
