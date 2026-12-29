package consensus

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"maps"
	"path/filepath"
	"slices"
	"sync"
	"testing"
	"time"

	"github.com/KilimcininKorOglu/oba/internal/logging"
	"github.com/KilimcininKorOglu/oba/internal/testutil"
)

const testHeartbeat = 10 * time.Millisecond

// memoryData is the content of a memoryMachine.
type memoryData struct {
	At       Position
	Servers  Members
	Commands []string
}

func (d memoryData) clone() memoryData {
	d.Commands = slices.Clone(d.Commands)
	return d
}

// memoryMachine keeps commands in memory. After a crash only disk is left.
type memoryMachine struct {
	mu        sync.Mutex
	data      memoryData
	disk      memoryData
	installed int
	broken    error // Apply returns it.
}

func (m *memoryMachine) State() (Position, Members, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.data.At, m.data.Servers, nil
}

func (m *memoryMachine) Apply(entries []Applied) ([]any, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.broken != nil {
		return nil, m.broken
	}
	results := make([]any, len(entries))
	for i, entry := range entries {
		if entry.Index != m.data.At.Index+1 {
			return nil, fmt.Errorf("entry %d after entry %d", entry.Index, m.data.At.Index)
		}
		m.data.At = entry.Position
		if entry.Members != nil {
			m.data.Servers = entry.Members
		}
		if entry.Command != nil {
			m.data.Commands = append(m.data.Commands, string(entry.Command))
			results[i] = "done " + string(entry.Command)
		}
	}
	return results, nil
}

func (m *memoryMachine) Sync() error {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.disk = m.data.clone()
	return nil
}

func (m *memoryMachine) commands() []string {
	m.mu.Lock()
	defer m.mu.Unlock()
	return slices.Clone(m.data.Commands)
}

type memorySnapshot struct{ data memoryData }

func (s memorySnapshot) Position() Position { return s.data.At }
func (s memorySnapshot) Close() error       { return nil }
func (s memorySnapshot) WriteTo(w io.Writer) (int64, error) {
	return 0, json.NewEncoder(w).Encode(s.data)
}

func (m *memoryMachine) Snapshot() (Snapshot, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	return memorySnapshot{m.data.clone()}, nil
}

type memoryIncoming struct {
	machine *memoryMachine
	data    memoryData
}

func (m *memoryMachine) Receive(r io.Reader) (Incoming, error) {
	in := &memoryIncoming{machine: m}
	return in, json.NewDecoder(r).Decode(&in.data)
}

func (in *memoryIncoming) Position() Position { return in.data.At }
func (in *memoryIncoming) Members() Members   { return in.data.Servers }
func (in *memoryIncoming) Discard() error     { return nil }
func (in *memoryIncoming) Install() error {
	in.machine.mu.Lock()
	defer in.machine.mu.Unlock()
	in.machine.data, in.machine.disk = in.data.clone(), in.data.clone()
	in.machine.installed++
	return nil
}

// testCluster runs nodes with real log files and clocks and a network in memory.
type testCluster struct {
	t        *testing.T
	dir      string
	first    Members
	mu       sync.Mutex
	nodes    map[uint64]*Node
	machines map[uint64]*memoryMachine
	alone    uint64 // The node that no other one can reach, 0 for none
}

func newCluster(t *testing.T, size uint64) *testCluster {
	t.Helper()
	c := &testCluster{t: t, dir: t.TempDir(), nodes: make(map[uint64]*Node), machines: make(map[uint64]*memoryMachine)}
	for id := range size {
		c.first = append(c.first, Member{ID: id + 1, Addr: "test"})
	}
	for id := range size {
		c.start(id+1, c.first)
	}
	t.Cleanup(func() {
		for id := range c.running() {
			testutil.NoError(t, c.stop(id))
		}
	})
	return c
}

// start starts a node with what it had on its disk.
func (c *testCluster) start(id uint64, bootstrap Members) *Node {
	c.t.Helper()
	c.mu.Lock()
	defer c.mu.Unlock()
	machine := &memoryMachine{}
	if old := c.machines[id]; old != nil {
		machine.data, machine.disk = old.disk.clone(), old.disk.clone()
	}
	node, err := Start(Config{
		ID: id, LogPath: filepath.Join(c.dir, fmt.Sprintf("%d.log", id)), Machine: machine, Transport: link{c, id},
		Logger: logging.NewNop(), Bootstrap: bootstrap, Heartbeat: testHeartbeat, SnapshotInterval: 20,
	})
	testutil.NoError(c.t, err)
	c.nodes[id], c.machines[id] = node, machine
	return node
}

func (c *testCluster) stop(id uint64) error {
	c.mu.Lock()
	node := c.nodes[id]
	delete(c.nodes, id)
	c.mu.Unlock()
	return node.Stop()
}

func (c *testCluster) running() map[uint64]*Node {
	c.mu.Lock()
	defer c.mu.Unlock()
	return maps.Clone(c.nodes)
}

func (c *testCluster) separate(id uint64) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.alone = id
}

func (c *testCluster) reach(from, to uint64) *Node {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.alone == from || c.alone == to {
		return nil
	}
	return c.nodes[to]
}

// link is the network of one node.
type link struct {
	cluster *testCluster
	id      uint64
}

func (l link) Send(to Member, m Message) {
	if node := l.cluster.reach(l.id, to.ID); node != nil {
		node.Receive(m)
	}
}

func (l link) SendSnapshot(ctx context.Context, to Member, m Message, data io.WriterTo) error {
	node := l.cluster.reach(l.id, to.ID)
	if node == nil {
		return errors.New("not reachable")
	}
	var buf bytes.Buffer
	if _, err := data.WriteTo(&buf); err != nil {
		return err
	}
	return node.ReceiveSnapshot(ctx, m, &buf)
}

// eventually waits until check returns true.
func (c *testCluster) eventually(what string, check func() bool) {
	c.t.Helper()
	for deadline := time.Now().Add(20 * time.Second); time.Now().Before(deadline); time.Sleep(testHeartbeat / 2) {
		if check() {
			return
		}
	}
	c.t.Fatalf("not in time: %s", what)
}

func (c *testCluster) leader() *Node {
	c.t.Helper()
	var leader *Node
	c.eventually("a leader", func() bool {
		for id, node := range c.running() {
			if node.Status().Ready && c.reach(id, id) != nil {
				leader = node
			}
		}
		return leader != nil
	})
	return leader
}

// write writes a command and tries again until a leader confirms it.
func (c *testCluster) write(command string) {
	c.t.Helper()
	c.eventually("write "+command, func() bool {
		leader := c.leader()
		ctx, cancel := context.WithTimeout(c.t.Context(), time.Second)
		defer cancel()
		result, _, err := leader.Propose(ctx, leader.Status().Term, []byte(command))
		if err == nil && result != "done "+command {
			c.t.Errorf("result of %q = %v", command, result)
		}
		return err == nil
	})
}

// change makes a member change. The leader can refuse it for a moment.
func (c *testCluster) change(request func(leader *Node) error) {
	c.t.Helper()
	c.eventually("a member change", func() bool {
		err := request(c.leader())
		early := errors.Is(err, ErrNotLeader) || errors.Is(err, ErrTransferring) || errors.Is(err, ErrChangePending)
		if err != nil && !early {
			c.t.Fatalf("member change: %v", err)
		}
		return err == nil
	})
}

// checkSame waits until all running nodes have the same commands and checks
// that all confirmed ones are there.
func (c *testCluster) checkSame(confirmed []string) {
	c.t.Helper()
	var want []string
	c.eventually("the same data on all nodes", func() bool {
		want = nil
		for id := range c.running() {
			got := c.machines[id].commands()
			if want != nil && !slices.Equal(got, want) {
				return false
			}
			want = got
		}
		return true
	})
	for _, command := range confirmed {
		if !slices.Contains(want, command) {
			c.t.Errorf("the confirmed %q is lost", command)
		}
	}
}

func TestSingleNodeKeepsConfirmedCommands(t *testing.T) {
	c := newCluster(t, 1)
	var confirmed []string
	for round := range 3 {
		for i := range 60 { // Longer than two snapshot intervals
			confirmed = append(confirmed, fmt.Sprintf("%d-%d", round, i))
			c.write(confirmed[len(confirmed)-1])
		}
		status := c.leader().Status()
		c.eventually("a shorter log", func() bool { return c.leader().Status().Base > status.Applied-60 })
		testutil.NoError(t, c.stop(1))
		c.start(1, c.first)
	}
	c.leader()
	testutil.Equal(t, "commands in their order", slices.Equal(c.machines[1].commands(), confirmed), true)
}

// A caller that has its result must find its command in the status. An answer to
// another server carries that index.
func TestStatusShowsAConfirmedCommand(t *testing.T) {
	c := newCluster(t, 1)
	leader := c.leader()
	for range 1000 {
		_, index, err := leader.Propose(t.Context(), leader.Status().Term, []byte("x"))
		testutil.NoError(t, err)
		if applied := leader.Status().Applied; applied < index {
			t.Fatalf("Applied = %d after the result of entry %d", applied, index)
		}
	}
}

func TestConcurrentCommandsGetTheirOwnResult(t *testing.T) {
	c := newCluster(t, 3)
	leader := c.leader()
	term := leader.Status().Term
	var wg sync.WaitGroup
	var mu sync.Mutex
	var confirmed []string
	for i := range 200 {
		wg.Go(func() {
			command := fmt.Sprint("c", i)
			result, index, err := leader.Propose(t.Context(), term, []byte(command))
			if err != nil || result != "done "+command || index == 0 {
				t.Errorf("Propose(%s) = %v, %d, %v", command, result, index, err)
			}
			mu.Lock()
			defer mu.Unlock()
			confirmed = append(confirmed, command)
		})
	}
	wg.Wait()
	c.checkSame(confirmed)
}

// Nodes stop one after the other while the cluster takes writes. What is not
// synced is lost with the node.
func TestClusterSurvivesStoppedNodes(t *testing.T) {
	c := newCluster(t, 3)
	var confirmed []string
	for round := range 6 {
		id := c.leader().Status().ID // Every second time a follower
		if round%2 == 1 {
			id = id%3 + 1
		}
		testutil.NoError(t, c.stop(id))
		for i := range 50 {
			confirmed = append(confirmed, fmt.Sprintf("%d-%d", round, i))
			c.write(confirmed[len(confirmed)-1])
		}
		c.start(id, c.first)
		c.checkSame(confirmed)
	}
	installed := 0
	for _, machine := range c.machines {
		installed += machine.installed
	}
	if installed == 0 {
		t.Error("no node that was far behind got the whole data")
	}
}

func TestSeparatedLeaderConfirmsNothing(t *testing.T) {
	c := newCluster(t, 3)
	c.write("before")
	old := c.leader()
	term := old.Status().Term
	c.separate(old.Status().ID)
	if _, _, err := old.Propose(t.Context(), term, []byte("lost")); !errors.Is(err, ErrUnknown) {
		t.Errorf("Propose without a majority = %v, want ErrUnknown", err)
	}
	c.write("after")
	c.separate(0)
	c.checkSame([]string{"before", "after"})
	testutil.Equal(t, "the unconfirmed command", slices.Contains(c.machines[1].commands(), "lost"), false)
}

// The caller checked its command against the data of another term.
func TestCommandOfAnotherTermIsRefused(t *testing.T) {
	c := newCluster(t, 1)
	c.write("one")
	leader := c.leader()
	last := leader.Status().Last
	if _, _, err := leader.Propose(t.Context(), leader.Status().Term-1, []byte("old")); !errors.Is(err, ErrNotLeader) {
		t.Errorf("Propose = %v, want ErrNotLeader", err)
	}
	testutil.Equal(t, "last entry", leader.Status().Last, last)
}

func TestNodeWaitsForAppliedIndex(t *testing.T) {
	c := newCluster(t, 3)
	leader := c.leader()
	follower := c.running()[leader.Status().ID%3+1]
	_, index, err := leader.Propose(t.Context(), leader.Status().Term, []byte("x"))
	testutil.NoError(t, err)
	testutil.NoError(t, follower.WaitApplied(t.Context(), index))
	testutil.Equal(t, "command on the follower", slices.Contains(c.machines[follower.Status().ID].commands(), "x"), true)

	ctx, cancel := context.WithTimeout(t.Context(), 3*testHeartbeat)
	defer cancel()
	if err := follower.WaitApplied(ctx, index+100); !errors.Is(err, context.DeadlineExceeded) {
		t.Errorf("WaitApplied of a later index = %v, want DeadlineExceeded", err)
	}
}

// A single server grows to three, then the first one leaves.
func TestMembersChangeWhileRunning(t *testing.T) {
	c := newCluster(t, 1)
	for i := range 60 {
		c.write(fmt.Sprint("early", i))
	}
	for id := uint64(2); id <= 3; id++ {
		c.start(id, nil)
		c.change(func(leader *Node) error { return leader.AddMember(t.Context(), id, "test") })
		c.eventually("a vote for the new member", func() bool { return c.leader().Status().Members.isVoter(id) })
	}
	c.write("three")
	c.checkSame([]string{"early0", "early59", "three"})

	// Its log must fit the data that it took from the leader.
	testutil.Equal(t, "took the whole data", c.machines[3].installed, 1)
	testutil.NoError(t, c.stop(3))
	c.start(3, nil)
	c.checkSame([]string{"early0", "early59", "three"})

	c.change(func(leader *Node) error { return leader.RemoveMember(t.Context(), 1) })
	testutil.NoError(t, c.stop(1))
	c.write("two")
	c.checkSame([]string{"three", "two"})
	testutil.Equal(t, "members", len(c.leader().Status().Members), 2)
}

// A leader notes regularly anew who answers. A request to remove it that comes
// just then must be tried again, and only a sole member is refused for good.
func TestLeaderLeavesWhileNobodyAnsweredYet(t *testing.T) {
	for size, want := range map[uint64]error{3: ErrNotLeader, 1: ErrInvalidChange} {
		leader := newCluster(t, size).leader()
		result := make(chan error, 1)
		posted := leader.post(func() {
			for _, peer := range leader.core.peers {
				peer.active = false
			}
			result <- leader.handOver()
		})
		testutil.Equal(t, "posted", posted, true)
		if err := <-result; !errors.Is(err, want) {
			t.Errorf("%d members: %v, want %v", size, err, want)
		}
		if leader.Status().Role != Leader {
			t.Errorf("%d members: the leader left without a successor", size)
		}
	}
}

// After a failed change the data is unknown, so the node must not go on.
func TestFailedMachineStopsNode(t *testing.T) {
	c := newCluster(t, 1)
	c.write("good")
	broken := errors.New("disk full")
	c.machines[1].mu.Lock()
	c.machines[1].broken = broken
	c.machines[1].mu.Unlock()
	node := c.leader()
	if _, _, err := node.Propose(t.Context(), node.Status().Term, []byte("bad")); !errors.Is(err, ErrUnknown) {
		t.Errorf("Propose = %v, want ErrUnknown", err)
	}
	<-node.Done()
	if err := c.stop(1); !errors.Is(err, broken) {
		t.Errorf("Stop = %v, want the error of the machine", err)
	}
	if _, _, err := node.Propose(t.Context(), 1, []byte("late")); !errors.Is(err, ErrStopped) {
		t.Errorf("Propose on a stopped node = %v, want ErrStopped", err)
	}
}

// A node without its log could vote twice in a term.
func TestDataWithoutLogIsRefused(t *testing.T) {
	path := filepath.Join(t.TempDir(), "raft.log")
	machine := &memoryMachine{data: memoryData{At: Position{Index: 5, Term: 1}}}
	node, err := Start(Config{ID: 1, LogPath: path, Machine: machine, Logger: logging.NewNop(), Bootstrap: Members{{ID: 1, Addr: "a"}}})
	if err == nil {
		testutil.NoError(t, node.Stop())
		t.Fatal("Start accepted data without a log")
	}
	if _, _, err := OpenLog(path); err == nil {
		t.Error("Start created a log")
	}
}
