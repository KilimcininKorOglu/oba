package raft

import (
	"bytes"
	"encoding/base64"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/KilimcininKorOglu/oba/internal/testutil"
)

// listMachine is a state machine whose state is the list of all applied DNs, so
// a lost, repeated or reordered command is visible. The snapshot holds padding
// bytes more.
type listMachine struct {
	mu      sync.Mutex
	applied []string
	padding int
}

func (m *listMachine) Apply(cmd *Command) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.applied = append(m.applied, cmd.DN)
	return nil
}

func (m *listMachine) Snapshot() ([]byte, error) {
	return []byte(m.String() + "\n" + strings.Repeat("x", m.padding)), nil
}

func (m *listMachine) Restore(data []byte) error {
	list, _, found := bytes.Cut(data, []byte("\n"))
	if !found {
		return fmt.Errorf("no list in %d bytes", len(data))
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	m.applied = strings.Fields(string(list))
	return nil
}

func (m *listMachine) String() string {
	m.mu.Lock()
	defer m.mu.Unlock()
	return strings.Join(m.applied, " ")
}

// names returns the DNs that proposeNames proposes.
func names(from, to int) string {
	var list []string
	for i := from; i < to; i++ {
		list = append(list, fmt.Sprintf("cn=%d", i))
	}
	return strings.Join(list, " ")
}

func proposeNames(t *testing.T, node *Node, from, to int) {
	t.Helper()
	for i := from; i < to; i++ {
		if err := node.Propose(&Command{Type: CmdDelete, DN: fmt.Sprintf("cn=%d", i)}); err != nil {
			t.Fatalf("propose %d: %v", i, err)
		}
	}
}

func eventually(t *testing.T, what string, ok func() bool) {
	t.Helper()
	for deadline := time.Now().Add(20 * time.Second); !ok(); time.Sleep(5 * time.Millisecond) {
		if time.Now().After(deadline) {
			t.Fatalf("timeout: %s", what)
		}
	}
}

// snapshotCluster runs nodes that keep their state below dir.
type snapshotCluster struct {
	dir      string
	size     int
	interval uint64
	padding  int
	network  *InMemoryNetwork
}

// start starts the node id as a server does: with an empty state machine that it
// rebuilds from its files.
func (c *snapshotCluster) start(t *testing.T, id int) *Node {
	t.Helper()
	node, err := c.open(id)
	testutil.NoError(t, err)
	testutil.NoError(t, node.restoreState())
	testutil.NoError(t, node.Start())
	return node
}

func (c *snapshotCluster) open(id int) (*Node, error) {
	var peers []*Peer
	for i := range c.size {
		peers = append(peers, &Peer{ID: uint64(i + 1)})
	}
	cfg := &NodeConfig{
		ID: uint64(id), Addr: "node", Peers: peers, DataDir: filepath.Join(c.dir, fmt.Sprint(id)),
		ElectionTimeout: 300 * time.Millisecond, HeartbeatTimeout: 20 * time.Millisecond, SnapshotInterval: c.interval,
	}
	if c.size > 1 {
		// A slow disk of a busy test machine must not cause an election.
		cfg.ElectionTimeout = 2 * time.Second
	}
	return NewNode(cfg, &listMachine{padding: c.padding}, c.network.NewTransport(uint64(id), "node"))
}

func stopNode(t *testing.T, node *Node) {
	t.Helper()
	node.Stop()
	testutil.NoError(t, node.state.Log().Close())
}

func stateOf(node *Node) string {
	return node.stateMachine.(*listMachine).String()
}

func leaderOf(t *testing.T, nodes ...*Node) *Node {
	t.Helper()
	var leader *Node
	eventually(t, "a leader is ready", func() bool {
		for _, node := range nodes {
			if node.leaderReady() {
				leader = node
				return true
			}
		}
		return false
	})
	return leader
}

func fileSize(t *testing.T, node *Node) int64 {
	t.Helper()
	info, err := os.Stat(filepath.Join(node.config.DataDir, "raft.log"))
	testutil.NoError(t, err)
	return info.Size()
}

// The log of a node must not grow without end, and a restart must give the same
// state from the shorter log.
func TestSnapshotShortensLog(t *testing.T) {
	cluster := &snapshotCluster{dir: t.TempDir(), size: 1, interval: 20, network: NewInMemoryNetwork()}
	node := cluster.start(t, 1)
	leaderOf(t, node)
	proposeNames(t, node, 0, 25)
	size := fileSize(t, node)
	proposeNames(t, node, 25, 325)
	if got := fileSize(t, node); got > 3*size {
		t.Errorf("the log has %d bytes after 325 commands and %d after 25", got, size)
	}
	testutil.Equal(t, "last index", node.state.Log().LastIndex(), 326)
	stopNode(t, node)

	for _, more := range []int{325, 330} { // The second start finds a log that the first one continued.
		node = cluster.start(t, 1)
		leaderOf(t, node)
		testutil.Equal(t, "state after a restart", stateOf(node), names(0, more))
		proposeNames(t, node, more, more+5)
		testutil.Equal(t, "state after new commands", stateOf(node), names(0, more+5))
		stopNode(t, node)
	}
}

func TestIntervalZeroTakesNoSnapshot(t *testing.T) {
	cluster := &snapshotCluster{dir: t.TempDir(), size: 1, network: NewInMemoryNetwork()}
	node := cluster.start(t, 1)
	leaderOf(t, node)
	proposeNames(t, node, 0, 50)
	testutil.Equal(t, "base of the log", node.state.Log().BaseIndex(), 0)
	stopNode(t, node)
	if _, err := os.Stat(node.snapshot.path); !os.IsNotExist(err) {
		t.Errorf("stat of the snapshot: %v, want no file", err)
	}
}

// A crash can come after the snapshot is saved and before the log is cut. The
// node then has both, and no command may count twice or get lost.
func TestCrashBetweenSnapshotAndLog(t *testing.T) {
	cluster := &snapshotCluster{dir: t.TempDir(), size: 1, network: NewInMemoryNetwork()}
	node := cluster.start(t, 1)
	leaderOf(t, node)
	proposeNames(t, node, 0, 10)
	data := testutil.Must(node.stateMachine.Snapshot())(t)
	index := node.LastApplied()
	testutil.NoError(t, node.snapshot.save(&Snapshot{Index: index, Term: node.state.Log().TermAt(index), Data: data}))
	proposeNames(t, node, 10, 15)
	stopNode(t, node)

	node = cluster.start(t, 1)
	leaderOf(t, node)
	testutil.Equal(t, "state", stateOf(node), names(0, 15))
	testutil.Equal(t, "base of the log", node.state.Log().BaseIndex(), index)
	stopNode(t, node)
}

// A follower that crashes while it installs a snapshot has entries in its log
// that the cluster may have replaced. Only the snapshot counts.
func TestCrashDuringInstall(t *testing.T) {
	cluster := &snapshotCluster{dir: t.TempDir(), size: 2, network: NewInMemoryNetwork()}
	node := testutil.Must(cluster.open(1))(t)
	replicate(t, node, &AppendEntriesArgs{Term: 1, Entries: entriesOf(1, 1, 5)})
	testutil.NoError(t, node.snapshot.save(&Snapshot{Index: 3, Term: 2, Data: []byte("cn=a cn=b\n")}))
	stopNode(t, node)

	node = testutil.Must(cluster.open(1))(t)
	testutil.NoError(t, node.restoreState())
	testutil.Equal(t, "state", stateOf(node), "cn=a cn=b")
	testutil.Equal(t, "last index", node.state.Log().LastIndex(), 3)
	testutil.Equal(t, "last term", node.state.Log().LastTerm(), 2)
	testutil.Equal(t, "last applied", node.LastApplied(), 3)
	testutil.Equal(t, "commit index", node.CommitIndex(), 3)
	stopNode(t, node)
}

// Without the snapshot the entries that the log no longer has are lost. A node
// that started anyway would serve and vote with a part of the data.
func TestDamagedSnapshotStopsStart(t *testing.T) {
	damages := map[string]func(t *testing.T, path string){
		"missing": testutilRemove,
		"changed byte": func(t *testing.T, path string) {
			raw := testutil.Must(os.ReadFile(path))(t)
			raw[len(raw)/2] ^= 1
			testutil.NoError(t, os.WriteFile(path, raw, 0o600))
		},
		"truncated": func(t *testing.T, path string) {
			testutil.NoError(t, os.Truncate(path, 10))
		},
	}
	for name, damage := range damages {
		t.Run(name, func(t *testing.T) {
			cluster := &snapshotCluster{dir: t.TempDir(), size: 1, interval: 5, network: NewInMemoryNetwork()}
			node := cluster.start(t, 1)
			leaderOf(t, node)
			proposeNames(t, node, 0, 20)
			stopNode(t, node)

			damage(t, node.snapshot.path)
			if _, err := cluster.open(1); err == nil {
				t.Error("the node opened its state")
			}
		})
	}
}

func testutilRemove(t *testing.T, path string) {
	testutil.Remove(t, path)
}

// A node that was away while the others cut their logs, and a new node, get the
// state in a snapshot and then the entries after it. The snapshot here needs
// several messages.
func TestFarBehindFollowerGetsSnapshot(t *testing.T) {
	cluster := &snapshotCluster{
		dir: t.TempDir(), size: 3, interval: 20, padding: 5*snapshotChunkSize/2 + 7, network: NewInMemoryNetwork(),
	}
	nodes := []*Node{cluster.start(t, 1), cluster.start(t, 2)}
	leader := leaderOf(t, nodes...)
	proposeNames(t, leader, 0, 90)
	if base := leader.state.Log().BaseIndex(); base == 0 {
		t.Fatal("the leader did not cut its log")
	}

	late := cluster.start(t, 3)
	eventually(t, "the new node has the state", func() bool { return stateOf(late) == names(0, 90) })
	proposeNames(t, leader, 90, 95)
	eventually(t, "the new node follows", func() bool { return stateOf(late) == names(0, 95) })
	stopNode(t, late)

	proposeNames(t, leader, 95, 200)
	late = cluster.start(t, 3)
	eventually(t, "the node has the state again", func() bool { return stateOf(late) == names(0, 200) })
	testutil.Equal(t, "the leader stayed", leader.IsLeader(), true)
	for _, node := range append(nodes, late) {
		stopNode(t, node)
	}
}

// Chunks can arrive twice, out of order or damaged. The follower asks for what
// it needs and never installs damaged data or an older state.
func TestSnapshotChunksAreChecked(t *testing.T) {
	cluster := &snapshotCluster{dir: t.TempDir(), size: 2, network: NewInMemoryNetwork()}
	node := testutil.Must(cluster.open(1))(t)
	t.Cleanup(func() { testutil.NoError(t, node.state.Log().Close()) })
	node.running.Store(1)

	snapshot := &Snapshot{Index: 10, Term: 1, Data: []byte("cn=a cn=b\n")}
	raw := append(snapshot.header(), snapshot.Data...)
	send := func(term, index uint64, raw []byte, from, to int) *SnapshotChunkReply {
		t.Helper()
		chunk := &SnapshotChunk{
			Term: term, LeaderID: 2, Index: index, SnapshotTerm: 1, Size: uint64(len(raw)), Offset: uint64(from), Data: raw[from:to],
		}
		return testutil.Must(DeserializeSnapshotChunkReply(node.handleSnapshotChunk(chunk.Serialize())))(t)
	}

	damaged := bytes.Clone(raw)
	damaged[len(damaged)-3] ^= 1
	send(1, 10, damaged, 0, len(damaged))
	testutil.Equal(t, "node runs after damaged data", node.installReceived(), true)
	testutil.Equal(t, "state after damaged data", stateOf(node), "")
	testutil.Equal(t, "last applied after damaged data", node.LastApplied(), 0)

	testutil.Equal(t, "next after the first part", send(1, 10, raw, 0, 7).Next, 7)
	testutil.Equal(t, "next after a repeated part", send(1, 10, raw, 0, 7).Next, 7)
	testutil.Equal(t, "next after a gap", send(1, 10, raw, 20, len(raw)).Next, 7)
	testutil.Equal(t, "installed before the end", send(1, 10, raw, 7, len(raw)).Installed, false)
	testutil.Equal(t, "node runs after the install", node.installReceived(), true)
	testutil.Equal(t, "state", stateOf(node), "cn=a cn=b")
	testutil.Equal(t, "installed", send(1, 10, raw, len(raw), len(raw)).Installed, true)

	old := &Snapshot{Index: 4, Term: 1, Data: []byte("cn=old\n")}
	rawOld := append(old.header(), old.Data...)
	testutil.Equal(t, "older snapshot counts as installed", send(1, 4, rawOld, 0, len(rawOld)).Installed, true)
	testutil.Equal(t, "node runs after an older snapshot", node.installReceived(), true)
	testutil.Equal(t, "state after an older snapshot", stateOf(node), "cn=a cn=b")

	replicate(t, node, &AppendEntriesArgs{Term: 3, PrevLogIndex: 10, PrevLogTerm: 1})
	next := &Snapshot{Index: 20, Term: 2, Data: []byte("cn=stale\n")}
	rawNext := append(next.header(), next.Data...)
	reply := send(2, 20, rawNext, 0, len(rawNext))
	testutil.Equal(t, "answer to an earlier leader", *reply, SnapshotChunkReply{Term: 3})
	testutil.Equal(t, "node runs after an earlier leader", node.installReceived(), true)
	testutil.Equal(t, "state after an earlier leader", stateOf(node), "cn=a cn=b")
}

// oldRaftLog is a raft.log that a version without snapshots wrote: eight commands
// of term 1 for cn=0 to cn=7.
const oldRaftLog = "LQAAAAEAAAAAAAAAAQAAAAAAAAAAGAAAAAEABABjbj0wAAAAAAAAAAAAAAAAAAAAAC0AAAACAAAAAAAAAAEAAAAAAAAAABgAAAABAAQAY249MQAAAAAAAAAAAAAAAAAAAAAtAAAAAwAAAAAAAAABAAAAAAAAAAAYAAAAAQAEAGNuPTIAAAAAAAAAAAAAAAAAAAAALQAAAAQAAAAAAAAAAQAAAAAAAAAAGAAAAAEABABjbj0zAAAAAAAAAAAAAAAAAAAAAC0AAAAFAAAAAAAAAAEAAAAAAAAAABgAAAABAAQAY249NAAAAAAAAAAAAAAAAAAAAAAtAAAABgAAAAAAAAABAAAAAAAAAAAYAAAAAQAEAGNuPTUAAAAAAAAAAAAAAAAAAAAALQAAAAcAAAAAAAAAAQAAAAAAAAAAGAAAAAEABABjbj02AAAAAAAAAAAAAAAAAAAAAC0AAAAIAAAAAAAAAAEAAAAAAAAAABgAAAABAAQAY249NwAAAAAAAAAAAAAAAAAAAAA="

// A node must keep all data when it is upgraded, and its long log gets shorter.
func TestUpgradeShortensOldLog(t *testing.T) {
	cluster := &snapshotCluster{dir: t.TempDir(), size: 1, interval: 5, network: NewInMemoryNetwork()}
	dir := filepath.Join(cluster.dir, "1")
	testutil.NoError(t, os.MkdirAll(dir, 0o700))
	raw := testutil.Must(base64.StdEncoding.DecodeString(oldRaftLog))(t)
	testutil.NoError(t, os.WriteFile(filepath.Join(dir, "raft.log"), raw, 0o600))

	for _, start := range []string{"first", "second"} {
		node := cluster.start(t, 1)
		eventually(t, "the node has all data after the "+start+" start", func() bool { return stateOf(node) == names(0, 8) })
		if node.state.Log().BaseIndex() == 0 {
			t.Errorf("the log is complete after the %s start, want a shorter one", start)
		}
		stopNode(t, node)
	}
}

// The leader sends messages all the time, so one can arrive while a node starts.
// The race detector watches this test.
func TestMessageDuringStart(t *testing.T) {
	cluster := &snapshotCluster{dir: t.TempDir(), size: 2, network: NewInMemoryNetwork()}
	for range 20 {
		node := testutil.Must(cluster.open(1))(t)
		var sender sync.WaitGroup
		sender.Go(func() {
			node.handleAppendEntries((&AppendEntriesArgs{Term: 1000, LeaderID: 2}).Serialize())
		})
		testutil.NoError(t, node.Start())
		sender.Wait()
		testutil.Equal(t, "leader", node.LeaderID(), 2)
		stopNode(t, node)
	}
}

// A term has one leader. Another node that claims the term must not change the
// leader or its log.
func TestLeaderRefusesSecondLeaderOfTerm(t *testing.T) {
	cluster := &snapshotCluster{dir: t.TempDir(), size: 1, network: NewInMemoryNetwork()}
	node := cluster.start(t, 1)
	leaderOf(t, node)
	last := node.state.Log().LastIndex()
	args := &AppendEntriesArgs{Term: node.Term(), LeaderID: 2, PrevLogIndex: last, PrevLogTerm: node.Term(), Entries: entriesOf(node.Term(), last+1, 1)}
	testutil.Equal(t, "accepted", replicate(t, node, args).Success, false)
	testutil.Equal(t, "leader", node.LeaderID(), 1)
	testutil.Equal(t, "last index", node.state.Log().LastIndex(), last)
	stopNode(t, node)
}

// A leader can send entries that the follower already has in its snapshot.
func TestFollowerSkipsEntriesInSnapshot(t *testing.T) {
	log := NewRaftLog()
	appendAll(t, log, entriesOf(1, 1, 10)...)
	testutil.NoError(t, log.Compact(8, 1, 0))
	node := newVoteTestNode(t, t.TempDir())
	testutil.NoError(t, node.state.Log().Close())
	node.state.log = log

	reply := replicate(t, node, &AppendEntriesArgs{
		Term: 1, PrevLogIndex: 5, PrevLogTerm: 1, Entries: entriesOf(1, 6, 7), LeaderCommit: 12,
	})
	testutil.Equal(t, "accepted", reply.Success, true)
	testutil.Equal(t, "last index", log.LastIndex(), 12)
	testutil.Equal(t, "commit index", node.CommitIndex(), 12)
	testutil.Equal(t, "term of the last entry in the snapshot", log.TermAt(8), 1)
}
