package raft

import (
	"errors"
	"sync/atomic"
	"testing"
	"time"
)

// slowStateMachine needs a moment for each command.
type slowStateMachine struct {
	*MockStateMachine
	started chan struct{}
	busy    atomic.Bool
}

func (sm *slowStateMachine) Apply(cmd *Command) error {
	sm.busy.Store(true)
	defer sm.busy.Store(false)
	close(sm.started)
	time.Sleep(100 * time.Millisecond)
	return sm.MockStateMachine.Apply(cmd)
}

// The server closes the database after Stop, so the node must not write to it
// any more when Stop returns.
func TestStopWaitsForRunningApply(t *testing.T) {
	sm := &slowStateMachine{MockStateMachine: NewMockStateMachine(), started: make(chan struct{})}
	cfg := &NodeConfig{
		ID: 1, Addr: "localhost:4445", DataDir: t.TempDir(),
		ElectionTimeout: 20 * time.Millisecond, HeartbeatTimeout: 5 * time.Millisecond,
	}
	node, err := NewNode(cfg, sm, NewInMemoryNetwork().NewTransport(1, cfg.Addr))
	if err != nil {
		t.Fatalf("NewNode: %v", err)
	}
	if err := node.Start(); err != nil {
		t.Fatalf("Start: %v", err)
	}
	t.Cleanup(node.Stop)

	proposed := make(chan error, 1)
	go func() {
		for !node.IsLeader() {
			time.Sleep(time.Millisecond)
		}
		proposed <- node.Propose(&Command{Type: CmdDelete, DN: "cn=slow"})
	}()
	select {
	case <-sm.started:
	case <-time.After(5 * time.Second):
		t.Fatal("the command was not applied")
	}

	node.Stop()
	if sm.busy.Load() {
		t.Error("Stop returned while a command was applied")
	}
	if got := sm.AppliedCount(); got != 1 {
		t.Errorf("applied %d commands, want 1", got)
	}
	// The caller gets the result or the stop error, but it never hangs.
	select {
	case err := <-proposed:
		if err != nil && !errors.Is(err, ErrNodeStopped) {
			t.Errorf("Propose: %v", err)
		}
	case <-time.After(5 * time.Second):
		t.Error("the proposal got no answer")
	}
}
