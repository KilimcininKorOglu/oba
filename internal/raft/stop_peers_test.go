package raft

import (
	"net"
	"testing"
	"time"
)

// silentPeer accepts connections and never answers.
func silentPeer(t *testing.T) string {
	t.Helper()
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("listen: %v", err)
	}
	t.Cleanup(func() {
		if err := listener.Close(); err != nil {
			t.Errorf("close listener: %v", err)
		}
	})
	return listener.Addr().String()
}

// A node must stop fast when one peer is unreachable and another one hangs.
// The reserved address 192.0.2.1 drops the connection attempts.
func TestStopDoesNotWaitForDeadPeers(t *testing.T) {
	peers := map[uint64]string{2: "192.0.2.1:4445", 3: silentPeer(t)}
	node, err := NewNode(&NodeConfig{
		ID: 1, Addr: "127.0.0.1:0", DataDir: t.TempDir(),
		Peers:           []*Peer{{ID: 1, Addr: "127.0.0.1:0"}, {ID: 2, Addr: peers[2]}, {ID: 3, Addr: peers[3]}},
		ElectionTimeout: 50 * time.Millisecond, HeartbeatTimeout: 20 * time.Millisecond,
	}, NewMockStateMachine(), NewTCPTransport("127.0.0.1:0", peers))
	if err != nil {
		t.Fatalf("NewNode: %v", err)
	}
	if err := node.Start(); err != nil {
		t.Fatalf("Start: %v", err)
	}
	time.Sleep(500 * time.Millisecond) // Several elections queue requests to both peers.

	start := time.Now()
	node.Stop()
	if took := time.Since(start); took > time.Second {
		t.Errorf("Stop took %v", took)
	}
}
