package consensus

import (
	"fmt"
	"math"
	"math/rand/v2"
)

// Role is the part that a node plays in its term.
type Role uint8

// Roles.
const (
	Follower Role = iota
	PreCandidate
	Candidate
	Leader
)

// String returns the name that the status API shows.
func (r Role) String() string {
	switch r {
	case PreCandidate, Candidate:
		return "candidate"
	case Leader:
		return "leader"
	default:
		return "follower"
	}
}

// Options are the settings of a Core.
type Options struct {
	ID uint64

	// ElectionTicks is the shortest time without a leader before an election.
	// Each node adds a random time of up to the same length.
	ElectionTicks  int
	HeartbeatTicks int

	// MaxMessageBytes limits the data in one message, MaxInFlight the number of
	// messages to one node without an answer.
	MaxMessageBytes int
	MaxInFlight     int

	Rand *rand.Rand
}

// Stored is what a node finds on its disk at start.
type Stored struct {
	HardState HardState
	Base      Position // The last entry that is no longer in the log
	Members   Members  // The members at Base
	Entries   []Entry

	// Applied is the last entry whose effect is in the data, and AppliedMembers
	// are the members at that entry.
	Applied        Position
	AppliedMembers Members
}

// history returns the log that fits the data. When a node stopped after it got
// the data of another node and before it replaced its log, the log does not hold
// the last applied entry. All of it is older than the data then.
func (s *Stored) history() (*history, error) {
	log, err := newHistory(s.Base, s.Members, s.Entries)
	if err != nil {
		return nil, err
	}
	if s.Applied.Index < s.Base.Index {
		return nil, fmt.Errorf("consensus: the data is at entry %d, but the log starts after entry %d", s.Applied.Index, s.Base.Index)
	}
	if !log.contains(s.Applied) {
		return newHistory(s.Applied, s.AppliedMembers, nil)
	}
	return log, nil
}

// Core is the Raft algorithm for one node. See the package documentation.
type Core struct {
	options Options

	hard        HardState
	hardChanged bool

	role   Role
	leader uint64 // 0 when unknown
	log    *history
	commit uint64

	// leaderCommit is the last entry that the leader confirmed when it sent its last
	// heartbeat. This node may not have it yet.
	leaderCommit uint64

	// handed is the last entry that Take returned, stored the last one on the
	// disk.
	handed uint64
	stored uint64

	elapsed   int // Ticks since the last sign of the leader, or since a quorum check
	timeout   int
	heartbeat int
	votes     map[uint64]bool

	peers    map[uint64]*progress // Only a leader uses it.
	first    uint64               // The first entry of this leader
	transfer uint64               // The node that takes over, 0 for none

	messages []Message
}

// NewCore creates the core of a node from what is on its disk. When the log on
// the disk does not fit the data, the base of the core differs from the stored
// one, and the owner must replace the stored log first.
func NewCore(options Options, stored *Stored) (*Core, error) {
	log, err := stored.history()
	if err != nil {
		return nil, err
	}
	last := log.last()
	if last.Term > stored.HardState.Term {
		return nil, fmt.Errorf("consensus: the last entry has the term %d, but the node only knows the term %d", last.Term, stored.HardState.Term)
	}
	c := &Core{
		options: options,
		hard:    stored.HardState,
		log:     log,
		commit:  stored.Applied.Index,
		handed:  last.Index,
		stored:  last.Index,
	}
	c.resetTimeout()
	if members := log.current().members; members.isVoter(options.ID) && members.majority() == 1 {
		c.timeout = 1 // A single server has nobody to wait for.
	}
	return c, nil
}

// Status describes the state of a node.
type Status struct {
	ID      uint64
	Role    Role
	Term    uint64
	Leader  uint64
	Commit  uint64
	Last    uint64
	Base    uint64
	Members Members

	// Match holds, on the leader, the last entry that each other member has.
	Match map[uint64]uint64
}

// Status returns the state of the node.
func (c *Core) Status() Status {
	status := Status{
		ID:      c.options.ID,
		Role:    c.role,
		Term:    c.hard.Term,
		Leader:  c.leader,
		Commit:  c.commit,
		Last:    c.log.last().Index,
		Base:    c.log.base.Index,
		Members: c.log.current().members,
	}
	if c.role == Leader {
		status.Match = make(map[uint64]uint64, len(c.peers))
		for id, peer := range c.peers {
			status.Match[id] = peer.match
		}
	}
	return status
}

// Take returns the work that came up since the last call.
func (c *Core) Take() Work {
	work := Work{
		Entries:  c.log.between(c.handed, c.log.last().Index, math.MaxInt),
		Messages: c.messages,
	}
	if c.hardChanged {
		hard := c.hard
		work.HardState = &hard
	}
	c.handed = c.log.last().Index
	c.messages = nil
	c.hardChanged = false
	return work
}

// Stored tells that the work of the last Take is on the disk. Call Take again
// after it, because it can end an election or commit entries.
func (c *Core) Stored() {
	c.stored = c.handed
	switch {
	case c.role == Leader:
		c.advanceCommit()
	case c.role == Candidate && !c.hardChanged:
		// The own vote counts only now. After a crash the node would not know
		// about it and could vote for another candidate in the same term.
		c.votes[c.options.ID] = true
		c.decideElection(false)
	}
}

// Committed returns the next entries that the node can apply after the entry
// applied. An entry is applied only when it is on the disk of this node too.
func (c *Core) Committed(applied uint64, maxBytes int) []Entry {
	return c.log.between(applied, min(c.commit, c.stored), maxBytes)
}

// Compact forgets the entries up to index. Their effect must be on the disk.
func (c *Core) Compact(index uint64) {
	c.log.compact(min(index, c.commit, c.stored))
}

// Disk returns what the disk of the node must hold after the last Take.
func (c *Core) Disk() *Stored {
	return &Stored{
		HardState: c.hard,
		Base:      c.log.base,
		Members:   c.log.members[0].members,
		Entries:   c.log.between(c.log.base.Index, c.handed, math.MaxInt),
	}
}

// NeedsData tells if the node must take the data that another node has at the
// position. When the log of this node holds the entry, it does not: the entries
// after it can be confirmed ones, and replacing the log would lose them.
func (c *Core) NeedsData(position Position) bool {
	if position.Index > c.commit && !c.log.contains(position) {
		return true
	}
	// Only committed entries are in the data of a node.
	c.commit = max(c.commit, position.Index)
	c.reply(Message{Kind: MsgAppendReply, Prev: Position{Index: c.commit}})
	return false
}

// Restore replaces the log after the node took the data of another node. Call it
// only when NeedsData returned true.
func (c *Core) Restore(position Position, members Members) {
	c.log = &history{base: position, members: []membersAt{{index: position.Index, members: members}}}
	c.commit = position.Index
	c.handed = position.Index
	c.stored = position.Index
	c.reply(Message{Kind: MsgAppendReply, Prev: position})
}

// reply sends an answer to the leader.
func (c *Core) reply(m Message) {
	if c.leader != 0 && c.leader != c.options.ID {
		m.To = c.leader
		c.send(m)
	}
}

func (c *Core) send(m Message) {
	m.From = c.options.ID
	if m.Term == 0 {
		m.Term = c.hard.Term
	}
	c.messages = append(c.messages, m)
}

func (c *Core) setHardState(hard HardState) {
	if c.hard != hard {
		c.hard = hard
		c.hardChanged = true
	}
}

func (c *Core) resetTimeout() {
	c.elapsed = 0
	c.timeout = c.options.ElectionTicks + c.options.Rand.IntN(c.options.ElectionTicks)
}

// becomeFollower follows the leader in the term. The leader can be unknown.
func (c *Core) becomeFollower(term, leader uint64) {
	if term > c.hard.Term {
		c.setHardState(HardState{Term: term})
	}
	c.role = Follower
	if c.leader != leader {
		c.leaderCommit = 0
	}
	c.leader = leader
	c.votes = nil
	c.peers = nil
	c.transfer = 0
	c.resetTimeout()
}

// Tick tells the core that one unit of time passed.
func (c *Core) Tick() {
	c.elapsed++
	if c.role == Leader {
		c.tickLeader()
		return
	}
	if c.elapsed >= c.timeout {
		// A member without a vote must forget the leader too, because a candidate
		// can need its answer: this node may have a vote and not know it yet.
		c.leader = 0
		c.resetTimeout()
		if c.log.current().members.isVoter(c.options.ID) {
			c.campaign(PreCandidate, false)
		}
	}
}

// Step handles a message of another node.
func (c *Core) Step(m Message) {
	if m.Term < c.hard.Term {
		c.answerOld(m)
		return
	}
	if m.Term > c.hard.Term && !c.adoptTerm(m) {
		return
	}
	switch m.Kind {
	case MsgPreVote, MsgVote:
		c.answerVote(m)
	case MsgPreVoteReply, MsgVoteReply:
		c.countVote(m)
	case MsgAppendReply, MsgHeartbeatReply:
		c.stepLeader(m)
	default:
		c.stepFollower(m)
	}
}

// answerOld tells the sender about the newer term. Without the answer to an old
// leader, a node with a newer term could never join it again.
func (c *Core) answerOld(m Message) {
	switch {
	case m.Kind.fromLeader():
		c.send(Message{Kind: MsgAppendReply, To: m.From, Reject: true})
	case m.Kind == MsgPreVote:
		c.send(Message{Kind: MsgPreVoteReply, To: m.From, Reject: true})
	}
}

// adoptTerm moves to the newer term of a message. It returns false when the
// node must ignore the message.
func (c *Core) adoptTerm(m Message) bool {
	switch {
	case m.Kind == MsgPreVote, m.Kind == MsgPreVoteReply && !m.Reject:
		return true // It names a term that has not started.
	case m.Kind == MsgVote && !m.Force && c.hasLeader():
		return false // A node that missed the leader must not end its term.
	case m.Kind.fromLeader():
		c.becomeFollower(m.Term, m.From)
	default:
		c.becomeFollower(m.Term, 0)
	}
	return true
}

// hasLeader tells if the node heard from a leader within the election timeout.
func (c *Core) hasLeader() bool {
	return c.leader != 0 && c.elapsed < c.options.ElectionTicks
}

// stepFollower handles a message of the leader of the present term.
func (c *Core) stepFollower(m Message) {
	if c.role == Leader {
		return // A term has one leader, so this message is not valid.
	}
	if c.role != Follower || c.leader != m.From {
		c.becomeFollower(m.Term, m.From)
	}
	c.elapsed = 0

	switch m.Kind {
	case MsgAppend:
		c.acceptEntries(m)
	case MsgHeartbeat, MsgCommit:
		// The leader sends only what this node confirmed before.
		c.commit = max(c.commit, min(m.Commit, c.log.last().Index))
		if m.Kind == MsgHeartbeat {
			c.leaderCommit = m.Prev.Index
			c.send(Message{Kind: MsgHeartbeatReply, To: m.From})
		}
	case MsgCampaign:
		if c.log.current().members.isVoter(c.options.ID) {
			c.campaign(Candidate, true)
		}
	}
}

// acceptEntries adds the entries of the leader to the log.
func (c *Core) acceptEntries(m Message) {
	if m.Prev.Index < c.commit {
		// The node has these entries. The answer tells the leader where to go on.
		c.send(Message{Kind: MsgAppendReply, To: m.From, Prev: Position{Index: c.commit}})
		return
	}
	if !c.log.contains(m.Prev) {
		fits := c.log.lastAtOrBelow(m.Prev.Index, m.Prev.Term)
		c.send(Message{Kind: MsgAppendReply, To: m.From, Reject: true, Prev: fits, Commit: m.Prev.Index})
		return
	}
	last := m.Prev.Index
	for _, entry := range m.Entries {
		if entry.Index != last+1 || !c.acceptEntry(entry) {
			return // No honest leader sends this.
		}
		last = entry.Index
	}
	c.commit = max(c.commit, min(m.Commit, last))
	c.send(Message{Kind: MsgAppendReply, To: m.From, Prev: Position{Index: last}})
}

func (c *Core) acceptEntry(entry Entry) bool {
	if c.log.contains(Position{Index: entry.Index, Term: entry.Term}) {
		return true
	}
	if entry.Index <= c.commit {
		return false
	}
	if entry.Index <= c.log.last().Index {
		c.log.cut(entry.Index)
		c.handed = min(c.handed, entry.Index-1)
		c.stored = min(c.stored, entry.Index-1)
	}
	return c.log.append(entry) == nil
}
