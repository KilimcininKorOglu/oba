package raft

import (
	"testing"
	"time"

	"github.com/KilimcininKorOglu/oba/internal/testutil"
)

// TestFormerLeaderWaitsBeforeItStands: a node starts an election only after an
// election timeout without a leader (Raft paper, section 5.2). A leader that
// learns of a newer term must wait too, or it takes the votes from the node that
// is about to win.
func TestFormerLeaderWaitsBeforeItStands(t *testing.T) {
	const timeout = 400 * time.Millisecond
	network := NewInMemoryNetwork()
	for _, id := range []uint64{2, 3} {
		agree := func(msgType uint8, data []byte) []byte {
			if msgType == RPCRequestVote {
				args := testutil.Must(DeserializeRequestVoteArgs(data))(t)
				return (&RequestVoteReply{Term: args.Term, VoteGranted: true}).Serialize()
			}
			args := testutil.Must(DeserializeAppendEntriesArgs(data))(t)
			return (&AppendEntriesReply{Term: args.Term, Success: true}).Serialize()
		}
		testutil.NoError(t, network.NewTransport(id, "peer").Listen(agree))
	}
	node := testutil.Must(NewNode(&NodeConfig{
		ID: 1, Addr: "node", Peers: []*Peer{{ID: 1}, {ID: 2}, {ID: 3}},
		ElectionTimeout: timeout, HeartbeatTimeout: 20 * time.Millisecond,
	}, NewMockStateMachine(), network.NewTransport(1, "node")))(t)
	testutil.NoError(t, node.Start())
	t.Cleanup(node.Stop)

	for deadline := time.Now().Add(10 * timeout); !node.IsLeader(); time.Sleep(5 * time.Millisecond) {
		if time.Now().After(deadline) {
			t.Fatal("the node did not become the leader")
		}
	}
	time.Sleep(3 * timeout) // Longer than any election timeout.

	// The candidate has no entries, so it gets no vote.
	next := node.Term() + 1
	node.handleRPC(RPCRequestVote, (&RequestVoteArgs{Term: next, CandidateID: 2}).Serialize())
	time.Sleep(timeout / 2)
	testutil.Equal(t, "term half an election timeout later", node.Term(), next)
	testutil.Equal(t, "the node leads", node.IsLeader(), false)
}
