package consensus

import (
	"encoding/json"
	"fmt"
	"slices"
)

// progress is what the leader knows about the log of another node.
type progress struct {
	match uint64 // The last entry that the node confirmed
	next  uint64 // The next entry to send

	// probing is true until the leader knows where the logs agree. It then sends
	// one message at a time. Later it sends without waiting for the answers.
	probing  bool
	waiting  bool     // A probe has no answer yet.
	inFlight []uint64 // The last entry of each message without an answer

	snapshot bool // The node gets the whole data now.
	active   bool // The node answered since the last quorum check.
}

func (p *progress) probe(next uint64) {
	p.next = max(next, p.match+1)
	p.probing, p.waiting, p.inFlight = true, false, nil
}

// confirm notes that the node has all entries up to index.
func (p *progress) confirm(index uint64) {
	if index > p.match {
		p.match = index
		p.snapshot = false
	}
	p.next = max(p.next, p.match+1)
	p.probing, p.waiting = false, false
	p.inFlight = slices.DeleteFunc(p.inFlight, func(last uint64) bool { return last <= index })
}

func (c *Core) becomeLeader() {
	c.role = Leader
	c.leader = c.options.ID
	c.votes = nil
	c.elapsed, c.heartbeat = 0, 0
	c.transfer = 0
	c.peers = make(map[uint64]*progress)
	c.followMembers()
	// Entries of earlier terms count as committed only together with one of this
	// term. An entry without data cannot fail.
	c.first = c.appendOwn(EntryStart, nil)
}

// followMembers makes the leader send to exactly the present members.
func (c *Core) followMembers() {
	members := c.log.current().members
	for id := range c.peers {
		if _, exists := members.Find(id); !exists {
			delete(c.peers, id)
		}
	}
	for _, member := range members {
		if member.ID != c.options.ID && c.peers[member.ID] == nil {
			// A new member counts as active, so that it gets time to answer.
			c.peers[member.ID] = &progress{next: c.log.last().Index + 1, probing: true, active: true}
		}
	}
}

// appendOwn adds an entry of the leader and sends it.
func (c *Core) appendOwn(kind EntryKind, data []byte) uint64 {
	entry := Entry{Index: c.log.last().Index + 1, Term: c.hard.Term, Kind: kind, Data: data}
	c.log.entries = append(c.log.entries, entry)
	c.sendToAll()
	return entry.Index
}

func (c *Core) sendToAll() {
	for _, member := range c.log.current().members { // Not the map: tests need one order.
		if peer := c.peers[member.ID]; peer != nil {
			c.sendEntries(member.ID, peer)
		}
	}
}

// Propose adds a command to the log and returns its index and term. The command
// is committed when an entry with this index and term is.
func (c *Core) Propose(data []byte) (Position, error) {
	if err := c.canPropose(); err != nil {
		return Position{}, err
	}
	return Position{Index: c.appendOwn(EntryCommand, data), Term: c.hard.Term}, nil
}

func (c *Core) canPropose() error {
	switch {
	case c.role != Leader:
		return ErrNotLeader
	case c.transfer != 0:
		return ErrTransferring
	default:
		return nil
	}
}

// AddLearner adds a member without a vote.
func (c *Core) AddLearner(id uint64, addr string) (Position, error) {
	if err := c.canPropose(); err != nil {
		return Position{}, err // Only the leader knows the present members.
	}
	if _, exists := c.log.current().members.Find(id); id == 0 || addr == "" || exists {
		return Position{}, fmt.Errorf("%w: node %d is a member or has no address", ErrInvalidChange, id)
	}
	return c.changeMembers(c.log.current().members.with(Member{ID: id, Addr: addr, Learner: true}))
}

// SetAddress changes the address of a member.
func (c *Core) SetAddress(id uint64, addr string) (Position, error) {
	if err := c.canPropose(); err != nil {
		return Position{}, err
	}
	member, exists := c.log.current().members.Find(id)
	if !exists || addr == "" {
		return Position{}, fmt.Errorf("%w: node %d is no member or gets no address", ErrInvalidChange, id)
	}
	member.Addr = addr
	return c.changeMembers(c.log.current().members.with(member))
}

// Promote gives a member its vote. The member must have caught up, because the
// cluster can need its answer at once.
func (c *Core) Promote(id uint64) (Position, error) {
	if err := c.canPropose(); err != nil {
		return Position{}, err
	}
	member, exists := c.log.current().members.Find(id)
	if !exists || !member.Learner {
		return Position{}, fmt.Errorf("%w: node %d is no member without a vote", ErrInvalidChange, id)
	}
	if peer := c.peers[id]; !peer.active || peer.match < c.commit {
		return Position{}, ErrNotCaughtUp
	}
	member.Learner = false
	return c.changeMembers(c.log.current().members.with(member))
}

// Remove removes a member. The leader must hand over before it is removed.
func (c *Core) Remove(id uint64) (Position, error) {
	if err := c.canPropose(); err != nil {
		return Position{}, err
	}
	if _, exists := c.log.current().members.Find(id); !exists || id == c.options.ID {
		return Position{}, fmt.Errorf("%w: node %d is no other member", ErrInvalidChange, id)
	}
	return c.changeMembers(c.log.current().members.without(id))
}

func (c *Core) changeMembers(members Members) (Position, error) {
	// With one change at a time, any two majorities share a node. The leader must
	// also have committed an entry, or it could miss a change of the last leader.
	if term, _ := c.log.term(c.commit); c.log.current().index > c.commit || term != c.hard.Term {
		return Position{}, ErrChangePending
	}
	data, err := json.Marshal(members)
	if err != nil {
		return Position{}, err
	}
	c.log.members = append(c.log.members, membersAt{index: c.log.last().Index + 1, members: members})
	c.followMembers()
	return Position{Index: c.appendOwn(EntryMembers, data), Term: c.hard.Term}, nil
}

// Transfer hands the leadership to another member. It fails silently when that
// member does not take over within an election timeout.
func (c *Core) Transfer(to uint64) error {
	if err := c.canPropose(); err != nil {
		return err
	}
	if to == c.options.ID || !c.log.current().members.isVoter(to) {
		return fmt.Errorf("%w: node %d cannot take over", ErrInvalidChange, to)
	}
	c.transfer = to
	c.elapsed = 0
	c.finishTransfer()
	return nil
}

// finishTransfer lets the other node take over when it has all entries.
func (c *Core) finishTransfer() {
	if peer := c.peers[c.transfer]; peer != nil && peer.match == c.log.last().Index {
		c.send(Message{Kind: MsgCampaign, To: c.transfer})
	}
}

func (c *Core) tickLeader() {
	c.heartbeat++
	if c.heartbeat >= c.options.HeartbeatTicks {
		c.heartbeat = 0
		for _, member := range c.log.current().members {
			if peer := c.peers[member.ID]; peer != nil {
				c.send(Message{Kind: MsgHeartbeat, To: member.ID, Prev: Position{Index: c.commit}, Commit: min(peer.match, c.commit)})
			}
		}
	}
	if c.elapsed >= c.options.ElectionTicks {
		c.elapsed = 0
		c.transfer = 0
		c.checkQuorum()
	}
}

// checkQuorum ends the leadership when no majority answered lately. Another
// leader can exist then.
func (c *Core) checkQuorum() {
	members := c.log.current().members
	answering := 1 // This node
	for id, peer := range c.peers {
		if peer.active && members.isVoter(id) {
			answering++
		}
		peer.active = false
	}
	if answering < members.majority() {
		c.becomeFollower(c.hard.Term, 0)
	}
}

// stepLeader handles the answer of a member.
func (c *Core) stepLeader(m Message) {
	peer := c.peers[m.From]
	if c.role != Leader || peer == nil {
		return
	}
	peer.active = true

	switch {
	case m.Kind == MsgHeartbeatReply:
		// Messages can be lost. One more shows if the node misses entries.
		peer.waiting = false
		if len(peer.inFlight) > 0 {
			peer.inFlight = peer.inFlight[1:]
		}
		if peer.match < c.log.last().Index {
			c.sendEntries(m.From, peer)
		}
	case m.Reject:
		c.stepBack(m, peer)
	case m.Prev.Index <= c.log.last().Index:
		c.confirmed(m, peer)
	}
}

// confirmed handles the answer that a member has all entries up to m.Prev.
func (c *Core) confirmed(m Message, peer *progress) {
	before := c.commit
	peer.confirm(m.Prev.Index)
	c.advanceCommit()
	if c.commit == before && peer.match <= c.commit && len(peer.inFlight) == 0 {
		// The others committed the entries before this member had them, so it did
		// not hear about it.
		c.send(Message{Kind: MsgCommit, To: m.From, Commit: peer.match})
	}
	c.finishTransfer()
	c.sendMore(m.From, peer)
}

// stepBack looks for the last entry that both logs have. The reply names the
// request in Commit, because a late reply to an earlier request says nothing.
func (c *Core) stepBack(m Message, peer *progress) {
	if m.Commit <= peer.match || peer.probing && m.Commit != peer.next-1 {
		return
	}
	peer.probe(c.log.lastAtOrBelow(m.Prev.Index, m.Prev.Term).Index + 1)
	c.sendEntries(m.From, peer)
}

// sendMore sends all entries that the node has not got yet.
func (c *Core) sendMore(id uint64, peer *progress) {
	for peer.next <= c.log.last().Index && c.canSend(peer) {
		c.sendEntries(id, peer)
	}
}

func (c *Core) canSend(peer *progress) bool {
	return !peer.snapshot && !peer.waiting && len(peer.inFlight) < c.options.MaxInFlight
}

// sendEntries sends the next message to a node, if it may send one.
func (c *Core) sendEntries(id uint64, peer *progress) {
	if !c.canSend(peer) {
		return
	}
	previous := peer.next - 1
	term, known := c.log.term(previous)
	if !known {
		peer.snapshot = true
		c.send(Message{Kind: MsgSnapshot, To: id})
		return
	}
	entries := c.log.between(previous, c.log.last().Index, c.options.MaxMessageBytes)
	c.send(Message{
		Kind:    MsgAppend,
		To:      id,
		Prev:    Position{Index: previous, Term: term},
		Commit:  c.commit,
		Entries: entries,
	})
	switch {
	case peer.probing:
		peer.waiting = true
	case len(entries) > 0:
		peer.next += uint64(len(entries))
		peer.inFlight = append(peer.inFlight, peer.next-1)
	}
}

// SnapshotDone tells the leader that sending the whole data to a node ended. The
// node has it up to index, or did not get it when index is 0. The leader goes on
// after the next answer of the node, because the node can have missed the end.
func (c *Core) SnapshotDone(id, index uint64) {
	if peer := c.peers[id]; peer != nil && peer.snapshot {
		peer.snapshot = false
		peer.probe(index + 1)
		peer.waiting = true
	}
}

// advanceCommit commits the entries that a majority has on its disks.
func (c *Core) advanceCommit() {
	members := c.log.current().members
	var stored []uint64
	for _, member := range members {
		switch {
		case member.Learner:
		case member.ID == c.options.ID:
			stored = append(stored, c.stored)
		default:
			stored = append(stored, c.peers[member.ID].match)
		}
	}
	slices.Sort(stored)
	index := stored[len(stored)-members.majority()]
	if term, known := c.log.term(index); index <= c.commit || !known || term != c.hard.Term {
		return
	}
	c.commit = index
	c.sendCommit()
}

// sendCommit tells the members about the new commit at once. Without this, a
// follower would apply the entries only after the next heartbeat.
func (c *Core) sendCommit() {
	for _, member := range c.log.current().members {
		if peer := c.peers[member.ID]; peer != nil && peer.match >= c.commit {
			c.send(Message{Kind: MsgCommit, To: member.ID, Commit: c.commit})
		}
	}
}
