package raft

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/KilimcininKorOglu/oba/internal/storage"
)

// These tests check the log rules of the Raft paper (section 5.3 and figure 2):
// an entry is on stable storage before the node acknowledges it, a conflicting
// entry removes all that follow it, and commitIndex never passes the last entry
// known to match the leader's log.

// entriesOf returns count command entries of one term that start at index first.
func entriesOf(term, first uint64, count int) []*LogEntry {
	entries := make([]*LogEntry, count)
	for i := range entries {
		entries[i] = &LogEntry{Index: first + uint64(i), Term: term, Type: LogEntryNoop}
	}
	return entries
}

// replicate sends args to node and returns the reply.
func replicate(t *testing.T, node *Node, args *AppendEntriesArgs) *AppendEntriesReply {
	t.Helper()
	args.LeaderID = 2
	reply, err := DeserializeAppendEntriesReply(node.handleAppendEntries(args.Serialize()))
	if err != nil {
		t.Fatalf("decode append reply: %v", err)
	}
	return reply
}

// reopen loads the log in dir as a restarted node does.
func reopen(t *testing.T, dir string) *RaftLog {
	t.Helper()
	log, err := NewRaftLogWithDir(dir)
	if err != nil {
		t.Fatalf("reopen log: %v", err)
	}
	t.Cleanup(func() {
		if err := log.Close(); err != nil && !errors.Is(err, os.ErrClosed) {
			t.Errorf("close log: %v", err)
		}
	})
	return log
}

func closeLog(t *testing.T, log *RaftLog) {
	t.Helper()
	if err := log.Close(); err != nil {
		t.Fatalf("close log: %v", err)
	}
}

func TestFollowerRefusesEntriesItCannotPersist(t *testing.T) {
	node := newVoteTestNode(t, t.TempDir())
	closeLog(t, node.state.Log()) // Every write fails from now on.

	reply := replicate(t, node, &AppendEntriesArgs{Term: 1, Entries: entriesOf(1, 1, 1), LeaderCommit: 1})
	if reply.Success {
		t.Error("the follower acknowledged an entry that is not on disk")
	}
	if got := node.state.Log().LastIndex(); got != 0 {
		t.Errorf("last index = %d, want 0", got)
	}
	if got := node.CommitIndex(); got != 0 {
		t.Errorf("commit index = %d, want 0", got)
	}
}

// startSingleNode starts a one-node cluster and waits until it leads.
func startSingleNode(t *testing.T) (*Node, *MockStateMachine) {
	t.Helper()
	cfg := &NodeConfig{
		ID: 1, Addr: "localhost:4445", DataDir: t.TempDir(),
		ElectionTimeout: 20 * time.Millisecond, HeartbeatTimeout: 5 * time.Millisecond,
	}
	sm := NewMockStateMachine()
	node, err := NewNode(cfg, sm, NewInMemoryNetwork().NewTransport(1, cfg.Addr))
	if err != nil {
		t.Fatalf("NewNode: %v", err)
	}
	if err := node.Start(); err != nil {
		t.Fatalf("start: %v", err)
	}
	t.Cleanup(node.Stop)

	for deadline := time.Now().Add(5 * time.Second); !node.IsLeader(); time.Sleep(time.Millisecond) {
		if time.Now().After(deadline) {
			t.Fatal("the node did not become leader")
		}
	}
	if err := node.Propose(&Command{Type: CmdDelete, DN: "cn=first"}); err != nil {
		t.Fatalf("first proposal: %v", err)
	}
	return node, sm
}

func TestLeaderRejectsProposalItCannotPersist(t *testing.T) {
	node, sm := startSingleNode(t)
	closeLog(t, node.state.Log())

	if err := node.Propose(&Command{Type: CmdDelete, DN: "cn=lost"}); err == nil {
		t.Error("the leader accepted a command that is not on disk")
	}
	if got := sm.AppliedCount(); got != 1 {
		t.Errorf("applied %d commands, want 1", got)
	}
}

// TestLeaderRejectsOversizedDN checks that a DN above the 16-bit length field is
// refused. A cut length would make every node stop when it applies the entry.
func TestLeaderRejectsOversizedDN(t *testing.T) {
	node, sm := startSingleNode(t)

	if err := node.Propose(&Command{Type: CmdDelete, DN: strings.Repeat("a", 70000)}); err == nil {
		t.Error("the leader accepted a DN that does not fit the format")
	}
	if err := node.Propose(&Command{Type: CmdDelete, DN: "cn=next"}); err != nil {
		t.Errorf("the next proposal failed: %v", err)
	}
	if got := sm.AppliedCount(); got != 2 {
		t.Errorf("applied %d commands, want 2", got)
	}
}

// TestFollowerAnswersQueuedProposal checks that a proposal that reaches the
// queue after the node lost the leadership does not wait forever.
func TestFollowerAnswersQueuedProposal(t *testing.T) {
	node := newVoteTestNode(t, t.TempDir())
	if err := node.Start(); err != nil {
		t.Fatalf("start: %v", err)
	}
	t.Cleanup(node.Stop)

	req := &proposeRequest{cmd: &Command{}, result: make(chan error, 1)}
	node.proposeCh <- req
	select {
	case err := <-req.result:
		if !errors.Is(err, ErrNotLeader) {
			t.Errorf("result = %v, want ErrNotLeader", err)
		}
	case <-time.After(5 * time.Second):
		t.Error("the proposal got no answer")
	}
}

func TestReplacedEntriesStayGoneAfterRestart(t *testing.T) {
	dir := t.TempDir()
	node := newVoteTestNode(t, dir)
	replicate(t, node, &AppendEntriesArgs{Term: 1, Entries: entriesOf(1, 1, 3)})
	reply := replicate(t, node, &AppendEntriesArgs{
		Term: 2, PrevLogIndex: 1, PrevLogTerm: 1, Entries: entriesOf(2, 2, 1),
	})
	if !reply.Success {
		t.Fatal("the new entry was refused")
	}
	closeLog(t, node.state.Log())

	log := reopen(t, dir)
	if log.LastIndex() != 2 || log.LastTerm() != 2 {
		t.Errorf("last entry = %d of term %d, want 2 of term 2", log.LastIndex(), log.LastTerm())
	}
}

// TestRestartAppliesOnlyCommittedEntries restarts a follower that holds entries
// which no majority had. The next leader replaces them, so the follower must
// apply the new entry and never the old ones.
func TestRestartAppliesOnlyCommittedEntries(t *testing.T) {
	put := func(term, index uint64, dn string) *LogEntry {
		command, err := (&Command{Type: CmdPut, DN: dn}).Serialize()
		if err != nil {
			t.Fatalf("serialize: %v", err)
		}
		return &LogEntry{Index: index, Term: term, Type: LogEntryCommand, Command: command}
	}
	apply := func(node *Node) string {
		node.running.Store(1)
		node.applyCommitted()
		node.running.Store(0)
		var names []string
		for _, cmd := range node.stateMachine.(*MockStateMachine).applied {
			names = append(names, cmd.DN)
		}
		return strings.Join(names, " ")
	}

	dir := t.TempDir()
	node := newVoteTestNode(t, dir)
	replicate(t, node, &AppendEntriesArgs{Term: 1, LeaderCommit: 1, Entries: []*LogEntry{
		put(1, 1, "committed"), put(1, 2, "lost-a"), put(1, 3, "lost-b"),
	}})
	if got := apply(node); got != "committed" {
		t.Fatalf("applied before the restart: %q", got)
	}
	closeLog(t, node.state.Log())

	restarted := newVoteTestNode(t, dir)
	restarted.state.SetLastApplied(0) // The cluster rebuilds its database at each start.
	if got := apply(restarted); got != "committed" {
		t.Errorf("applied before a leader is known: %q, want only the committed entry", got)
	}
	replicate(t, restarted, &AppendEntriesArgs{
		Term: 2, PrevLogIndex: 1, PrevLogTerm: 1, LeaderCommit: 2, Entries: []*LogEntry{put(2, 2, "new")},
	})
	if got := apply(restarted); got != "committed new" {
		t.Errorf("applied with the new leader: %q, want %q", got, "committed new")
	}
}

// TestPartialRecordIsDropped simulates a crash in the middle of an append.
func TestPartialRecordIsDropped(t *testing.T) {
	dir := t.TempDir()
	node := newVoteTestNode(t, dir)
	replicate(t, node, &AppendEntriesArgs{Term: 1, Entries: entriesOf(1, 1, 2)})
	closeLog(t, node.state.Log())

	path := filepath.Join(dir, "raft.log")
	info, err := os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.Truncate(path, info.Size()-3); err != nil {
		t.Fatal(err)
	}

	restarted := newVoteTestNode(t, dir)
	if got := restarted.state.Log().LastIndex(); got != 1 {
		t.Fatalf("last index = %d, want 1", got)
	}
	replicate(t, restarted, &AppendEntriesArgs{
		Term: 1, PrevLogIndex: 1, PrevLogTerm: 1, Entries: entriesOf(1, 2, 2),
	})
	closeLog(t, restarted.state.Log())
	if got := reopen(t, dir).LastIndex(); got != 3 {
		t.Errorf("last index after the next appends = %d, want 3", got)
	}
}

func TestCommitStopsAtLastMatchingEntry(t *testing.T) {
	node := newVoteTestNode(t, t.TempDir())
	replicate(t, node, &AppendEntriesArgs{Term: 1, Entries: entriesOf(1, 1, 3)})

	// The new leader knows only that entry 1 matches.
	replicate(t, node, &AppendEntriesArgs{Term: 2, PrevLogIndex: 1, PrevLogTerm: 1, LeaderCommit: 3})
	if got := node.CommitIndex(); got != 1 {
		t.Errorf("commit index = %d, want 1", got)
	}
}

func TestFollowerFarBehindCatchesUp(t *testing.T) {
	const count = 12000
	network := NewInMemoryNetwork()
	nodes := make([]*Node, 2)
	for i := range nodes {
		id := uint64(i + 1)
		cfg := &NodeConfig{
			ID: id, Addr: "node", Peers: []*Peer{{ID: 1}, {ID: 2}},
			ElectionTimeout: time.Hour, HeartbeatTimeout: time.Minute,
		}
		transport := network.NewTransport(id, cfg.Addr)
		node, err := NewNode(cfg, NewMockStateMachine(), transport)
		if err != nil {
			t.Fatalf("NewNode: %v", err)
		}
		if err := transport.Listen(node.handleRPC); err != nil {
			t.Fatalf("listen: %v", err)
		}
		nodes[i] = node
	}

	leader, follower := nodes[0], nodes[1]
	for first := 1; first <= count; first += 1000 {
		args := &AppendEntriesArgs{Term: 1, Entries: entriesOf(1, uint64(first), 1000)}
		if first > 1 {
			args.PrevLogIndex, args.PrevLogTerm = uint64(first-1), 1
		}
		replicate(t, leader, args)
	}
	leader.state.BecomeLeader(1)
	leader.state.SetNextIndex(2, 1)

	for range 50 {
		leader.replicateTo(2)
	}
	if got := follower.state.Log().LastIndex(); got != count {
		t.Errorf("follower holds %d entries, want %d", got, count)
	}
}

// TestCorruptSnapshotKeepsDatabase checks that a snapshot whose entry count is
// too high is refused before the database is emptied.
func TestCorruptSnapshotKeepsDatabase(t *testing.T) {
	source := NewMockStorageEngine()
	source.entries["dc=new"] = storage.NewEntry("dc=new")
	data, err := NewObaDBStateMachine(source).Snapshot()
	if err != nil {
		t.Fatalf("snapshot: %v", err)
	}
	data[5]++ // [version:1][mainLen:4][count:4]

	target := NewMockStorageEngine()
	target.entries["dc=kept"] = storage.NewEntry("dc=kept")
	if err := NewObaDBStateMachine(target).Restore(data); err == nil {
		t.Error("the corrupt snapshot was accepted")
	}
	if len(target.entries) != 1 || !target.HasEntry("dc=kept") {
		t.Errorf("entries = %v, want only dc=kept", target.entries)
	}
}
