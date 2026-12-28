package consensus

import (
	"encoding/json"
	"errors"
	"fmt"
	"slices"
)

// Errors of a request to the leader.
var (
	// ErrNotLeader means that another node orders the commands now.
	ErrNotLeader = errors.New("consensus: this node is not the leader")
	// ErrTransferring means that the leader is handing over its role.
	ErrTransferring = errors.New("consensus: the leader is handing over")
	// ErrChangePending means that an earlier change of the members is not
	// complete.
	ErrChangePending = errors.New("consensus: another member change is not complete")
	// ErrInvalidChange means that a change does not fit the present members.
	ErrInvalidChange = errors.New("consensus: invalid member change")
	// ErrNotCaughtUp means that a member does not have the data yet.
	ErrNotCaughtUp = errors.New("consensus: the member has not caught up")
)

// EntryKind tells what the data of an entry is.
type EntryKind uint8

// Entry kinds.
const (
	EntryCommand EntryKind = iota
	EntryStart             // The first entry of a new leader, without data
	EntryMembers           // The members from this entry on
)

// Entry is one position in the replicated log.
type Entry struct {
	Index uint64
	Term  uint64
	Kind  EntryKind
	Data  []byte
}

// Position names an entry of the log.
type Position struct {
	Index uint64
	Term  uint64
}

// HardState must be on the disk before a node answers a message.
type HardState struct {
	Term uint64
	Vote uint64 // The node that got the vote in Term, 0 for none
}

// Member is a server of the cluster.
type Member struct {
	ID      uint64 `json:"id"`
	Addr    string `json:"addr"`
	Learner bool   `json:"learner,omitempty"` // It gets the data and has no vote.
}

// Members are the servers of a cluster, sorted by ID.
type Members []Member

// Find returns the member with the ID.
func (m Members) Find(id uint64) (Member, bool) {
	i := slices.IndexFunc(m, func(member Member) bool { return member.ID == id })
	if i < 0 {
		return Member{}, false
	}
	return m[i], true
}

// isVoter tells if the node takes part in elections.
func (m Members) isVoter(id uint64) bool {
	member, exists := m.Find(id)
	return exists && !member.Learner
}

// majority returns how many votes decide.
func (m Members) majority() int {
	voters := 0
	for _, member := range m {
		if !member.Learner {
			voters++
		}
	}
	return voters/2 + 1
}

// with returns the members with one member added or replaced.
func (m Members) with(member Member) Members {
	changed := append(m.without(member.ID), member)
	slices.SortFunc(changed, func(a, b Member) int {
		if a.ID < b.ID {
			return -1
		}
		return 1
	})
	return changed
}

// without returns a copy of the members without one member.
func (m Members) without(id uint64) Members {
	return slices.DeleteFunc(slices.Clone(m), func(member Member) bool { return member.ID == id })
}

// decodeMembers reads the data of an entry of the kind EntryMembers.
func decodeMembers(data []byte) (Members, error) {
	var members Members
	if err := json.Unmarshal(data, &members); err != nil {
		return nil, fmt.Errorf("read members: %w", err)
	}
	return members, nil
}

// MessageKind is the kind of a message between two nodes.
type MessageKind uint8

// Message kinds.
const (
	MsgPreVote MessageKind = iota
	MsgPreVoteReply
	MsgVote
	MsgVoteReply
	MsgAppend
	MsgAppendReply
	MsgHeartbeat
	MsgHeartbeatReply
	MsgCommit   // More entries are committed. It needs no answer.
	MsgSnapshot // The receiver is so far behind that it needs the whole data.
	MsgCampaign // The receiver takes over from the leader.
)

// fromLeader tells if only the leader of the term sends this kind.
func (k MessageKind) fromLeader() bool {
	return k == MsgAppend || k == MsgHeartbeat || k == MsgCommit || k == MsgSnapshot || k == MsgCampaign
}

// Message is sent from one node to another.
type Message struct {
	Kind MessageKind
	From uint64
	To   uint64
	Term uint64

	// Prev is the entry before Entries, the last entry of a candidate, the
	// position of a snapshot, in a heartbeat the last confirmed entry, or in a
	// reply the last entry that fits.
	Prev    Position
	Commit  uint64
	Entries []Entry

	Reject bool // The answer to a request is no.
	Force  bool // The leader asked for this election, so its lease does not count.
}

// Work is what the owner of a Core must do, in this order: store HardState and
// Entries, sync them, send Messages and call Core.Stored. It can send the
// messages of kind MsgAppend first when HardState is nil.
type Work struct {
	HardState *HardState

	// Entries replace all stored entries from the index of the first one on.
	Entries []Entry

	Messages []Message
}

// Empty tells if there is nothing to do.
func (w *Work) Empty() bool {
	return w.HardState == nil && len(w.Entries) == 0 && len(w.Messages) == 0
}
