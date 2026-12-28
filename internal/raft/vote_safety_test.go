package raft

import (
	"os"
	"path/filepath"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

// These tests check the election safety rule of the Raft paper (section 5.2
// and figure 2): a node votes for at most one candidate per term, and
// currentTerm and votedFor are on stable storage before it answers an RPC.

// newVoteTestNode creates a node that keeps its state in dir and never starts
// an election by itself.
func newVoteTestNode(t *testing.T, dir string) *Node {
	t.Helper()
	cfg := &NodeConfig{
		ID:               1,
		Addr:             "localhost:4445",
		DataDir:          dir,
		ElectionTimeout:  time.Hour,
		HeartbeatTimeout: 50 * time.Millisecond,
	}
	node, err := NewNode(cfg, NewMockStateMachine(), NewInMemoryNetwork().NewTransport(1, cfg.Addr))
	if err != nil {
		t.Fatalf("NewNode: %v", err)
	}
	return node
}

// requestVote asks node for a vote and reports whether it was granted.
func requestVote(t *testing.T, node *Node, term, candidate uint64) bool {
	t.Helper()
	args := &RequestVoteArgs{Term: term, CandidateID: candidate}
	reply, err := DeserializeRequestVoteReply(node.handleRequestVote(args.Serialize()))
	if err != nil {
		t.Errorf("decode vote reply: %v", err)
		return false
	}
	return reply.VoteGranted
}

// heartbeat sends an empty AppendEntries to node and returns the reply.
func heartbeat(t *testing.T, node *Node, term, leader uint64) *AppendEntriesReply {
	t.Helper()
	args := &AppendEntriesArgs{Term: term, LeaderID: leader}
	reply, err := DeserializeAppendEntriesReply(node.handleAppendEntries(args.Serialize()))
	if err != nil {
		t.Fatalf("decode append reply: %v", err)
	}
	return reply
}

func TestVoteRefusedWhenTermCannotBePersisted(t *testing.T) {
	node := newVoteTestNode(t, t.TempDir())
	node.state.SetDataDir(filepath.Join(t.TempDir(), "missing"))

	if requestVote(t, node, 5, 2) {
		t.Error("vote granted although it could not be persisted")
	}
	if got := node.Term(); got != 0 {
		t.Errorf("term = %d, want 0 unchanged", got)
	}
	if got := node.state.VotedFor(); got != 0 {
		t.Errorf("votedFor = %d, want 0 unchanged", got)
	}
	if heartbeat(t, node, 5, 2).Success {
		t.Error("entries of a term that could not be persisted were accepted")
	}
}

func TestVoteSurvivesRestart(t *testing.T) {
	dir := t.TempDir()
	if !requestVote(t, newVoteTestNode(t, dir), 5, 2) {
		t.Fatal("first vote refused")
	}

	restarted := newVoteTestNode(t, dir)
	if requestVote(t, restarted, 5, 3) {
		t.Error("second candidate got a vote in the same term after a restart")
	}
	if got := restarted.state.VotedFor(); got != 2 {
		t.Errorf("votedFor = %d, want 2", got)
	}
}

func TestTermFromLeaderSurvivesRestart(t *testing.T) {
	dir := t.TempDir()
	if !heartbeat(t, newVoteTestNode(t, dir), 7, 2).Success {
		t.Fatal("heartbeat refused")
	}

	if got := newVoteTestNode(t, dir).Term(); got != 7 {
		t.Errorf("term after restart = %d, want 7", got)
	}
}

func TestStepDownInSameTermKeepsVote(t *testing.T) {
	node := newVoteTestNode(t, t.TempDir())
	if !requestVote(t, node, 5, 2) {
		t.Fatal("first vote refused")
	}
	node.state.SetState(StateCandidate)

	if !heartbeat(t, node, 5, 2).Success {
		t.Fatal("heartbeat refused")
	}
	if requestVote(t, node, 5, 3) {
		t.Error("node voted twice in term 5 after it stepped down")
	}
}

func TestConcurrentCandidatesGetOneVote(t *testing.T) {
	node := newVoteTestNode(t, "")
	var granted atomic.Int32
	var wg sync.WaitGroup
	for id := uint64(2); id < 40; id++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			if requestVote(t, node, 5, id) {
				granted.Add(1)
			}
		}()
	}
	wg.Wait()

	if got := granted.Load(); got != 1 {
		t.Errorf("%d candidates got a vote in one term, want 1", got)
	}
}

func TestCandidateZeroGetsNoVote(t *testing.T) {
	node := newVoteTestNode(t, "")
	if requestVote(t, node, 5, 0) {
		t.Error("candidate 0 got a vote that no other request can see")
	}
}

func TestTruncatedTermFileStopsStart(t *testing.T) {
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "term.dat"), []byte{1, 2, 3}, 0o600); err != nil {
		t.Fatalf("seed term file: %v", err)
	}

	if _, err := NewNodeStateWithDir(dir); err == nil {
		t.Error("node started without knowing its last vote")
	}
}
