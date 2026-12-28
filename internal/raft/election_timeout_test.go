package raft

import (
	"testing"
	"time"
)

// TestLostElectionWaitsForTimeout checks the rule of the Raft paper (section
// 5.2) that a candidate starts a new election only when its election timeout
// elapses. A node without reachable peers must not burn through terms.
func TestLostElectionWaitsForTimeout(t *testing.T) {
	const (
		timeout = 100 * time.Millisecond
		runTime = time.Second
	)
	cfg := &NodeConfig{
		ID:               1,
		Addr:             "localhost:4445",
		Peers:            []*Peer{{ID: 2, Addr: "localhost:4446"}, {ID: 3, Addr: "localhost:4447"}},
		ElectionTimeout:  timeout,
		HeartbeatTimeout: 20 * time.Millisecond,
	}
	node, err := NewNode(cfg, NewMockStateMachine(), NewInMemoryNetwork().NewTransport(1, cfg.Addr))
	if err != nil {
		t.Fatalf("NewNode: %v", err)
	}
	if err := node.Start(); err != nil {
		t.Fatalf("start: %v", err)
	}
	time.Sleep(runTime)
	node.Stop()

	got := node.Term()
	if got == 0 {
		t.Error("node started no election without a leader")
	}
	if limit := uint64(runTime/timeout) + 1; got > limit {
		t.Errorf("node reached term %d in %v, want at most %d", got, runTime, limit)
	}
}
