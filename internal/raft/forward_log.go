package raft

import (
	"errors"
	"fmt"
)

// The leader answers a forwarded log entry with one of these bytes. A node of an
// older version does not know the message and answers with no byte.
const (
	forwardStored  byte = 1 // the cluster has the entry
	forwardLater   byte = 2 // the node cannot take it now, for example as a follower
	forwardRefused byte = 3 // the node can never take it
)

// ErrLogRefused reports a log entry that the leader can never store.
var ErrLogRefused = errors.New("raft: the leader refused the log entry")

// SetLogReceiver sets the function that stores a log entry of another node on
// the leader. Call it before Start.
func (cb *ClusterBackend) SetLogReceiver(store func(data []byte) error) {
	cb.node.storeForwarded = store
}

// LeaderReady tells if this node is the leader and has applied all entries of
// the earlier leaders.
func (cb *ClusterBackend) LeaderReady() bool {
	return cb.node.leaderReady()
}

// ForwardLog sends a log entry to the leader over the Raft address of the
// cluster. It returns false without an error when a later try can succeed.
func (cb *ClusterBackend) ForwardLog(data []byte) (bool, error) {
	leaderID := cb.node.LeaderID()
	if leaderID == 0 || leaderID == cb.node.ID() {
		return false, nil
	}
	reply, err := cb.transport.SendAlone(leaderID, RPCForwardLog, data)
	if err != nil {
		cb.node.logger.Debug("log entry not forwarded", "leader", leaderID, "error", err)
		return false, nil
	}
	if len(reply) == 0 || reply[0] == forwardLater {
		return false, nil
	}
	if reply[0] != forwardStored {
		return false, fmt.Errorf("%w: answer %d of node %d", ErrLogRefused, reply[0], leaderID)
	}
	return true, nil
}

func (n *Node) handleForwardLog(data []byte) []byte {
	if n.storeForwarded == nil {
		return []byte{forwardRefused}
	}
	if !n.leaderReady() {
		return []byte{forwardLater}
	}
	if err := n.storeForwarded(data); err != nil {
		n.logger.Warn("forwarded log entry not stored", "error", err)
		if n.IsLeader() && n.isRunning() {
			return []byte{forwardRefused}
		}
		return []byte{forwardLater}
	}
	return []byte{forwardStored}
}

// leaderReady tells if this node leads and has applied an entry of its own term,
// and so all entries of the earlier leaders.
func (n *Node) leaderReady() bool {
	return n.IsLeader() && n.state.Log().TermAt(n.state.LastApplied()) == n.Term()
}
