package consensus

import (
	"errors"
	"math/rand/v2"
	"slices"
	"testing"

	"github.com/KilimcininKorOglu/oba/internal/testutil"
)

// quietSim returns a cluster without disturbances that has a leader and one
// confirmed write.
func quietSim(t *testing.T, size int) *sim {
	t.Helper()
	s := newSim(t, 1, size)
	for range 30 {
		s.tick()
		s.deliverAll()
	}
	s.write()
	s.deliverAll()
	testutil.Equal(t, "confirmed writes", len(s.acked), 1)
	return s
}

func (s *sim) run(ticks int) {
	for range ticks {
		s.tick()
		s.deliverAll()
	}
}

// isolate cuts a node off from all others.
func (s *sim) isolate(id uint64) {
	for other := range s.nodes {
		s.cut[pair(id, other)] = true
	}
}

// A leader without a majority must stop, because the others can have a new one.
func TestLeaderWithoutMajorityStepsDown(t *testing.T) {
	s := quietSim(t, 3)
	old := s.leader()
	s.isolate(old.id)
	s.run(60)

	testutil.Equal(t, "role of the separated leader", old.core.role == Leader, false)
	last := old.core.log.last()
	if _, err := old.core.Propose([]byte("lost")); !errors.Is(err, ErrNotLeader) {
		t.Errorf("Propose on the separated leader = %v, want ErrNotLeader", err)
	}
	testutil.Equal(t, "last entry after the refusal", old.core.log.last(), last)
	if leader := s.leader(); leader == nil || leader.id == old.id {
		t.Fatal("the majority has no new leader")
	}
	s.settle()
}

// A node that comes back must not end the term of a leader that works.
func TestReturningNodeDoesNotDisturb(t *testing.T) {
	s := quietSim(t, 3)
	leader := s.leader()
	term := leader.core.hard.Term
	away := leader.id%3 + 1
	s.isolate(away)
	s.run(200)
	testutil.Equal(t, "term of the separated node", s.nodes[away].core.hard.Term, term)

	clear(s.cut)
	s.run(60)
	testutil.Equal(t, "leader", s.leader().id, leader.id)
	testutil.Equal(t, "term", s.leader().core.hard.Term, term)
}

// Also a real vote request, which names a new term, must not end the term while
// the leader works. A removed or an older node can send one.
func TestVoteRequestDoesNotEndWorkingTerm(t *testing.T) {
	s := quietSim(t, 3)
	leader := s.leader()
	term := leader.core.hard.Term
	for _, n := range s.nodes {
		n.core.Step(Message{Kind: MsgVote, From: 9, To: n.id, Term: term + 5, Prev: Position{Index: 1000, Term: term + 4}})
		testutil.Equal(t, "term", n.core.hard.Term, term)
	}
	testutil.Equal(t, "leader", s.leader().id, leader.id)
}

func TestTransferMovesLeadership(t *testing.T) {
	s := quietSim(t, 3)
	leader := s.leader()
	next := leader.id%3 + 1
	testutil.NoError(t, leader.core.Transfer(next))
	last := leader.core.log.last()
	if _, err := leader.core.Propose([]byte("x")); !errors.Is(err, ErrTransferring) {
		t.Errorf("Propose during a transfer = %v, want ErrTransferring", err)
	}
	testutil.Equal(t, "last entry after the refusal", leader.core.log.last(), last)
	s.work(leader)
	s.deliverAll()
	testutil.Equal(t, "leader", s.leader().id, next)
	s.settle()
}

// A single server grows to a cluster of three and back while it takes writes.
func TestMembersJoinAndLeave(t *testing.T) {
	s := quietSim(t, 1)
	for range 2 {
		leader := s.leader()
		testutil.NoError(t, s.addMember(leader))
		id := s.nextID
		if _, err := leader.core.Promote(id); !errors.Is(err, ErrNotCaughtUp) {
			t.Errorf("Promote of a member without the data = %v, want ErrNotCaughtUp", err)
		}
		testutil.Equal(t, "vote of the new member", leader.core.log.current().members.isVoter(id), false)
		s.work(leader)
		s.run(10)
		_, err := leader.core.Promote(id)
		testutil.NoError(t, err)
		s.work(leader)
		s.run(10)
		s.write()
		s.deliverAll()
	}
	s.compare()
	members := s.leader().core.Status().Members
	testutil.Equal(t, "members", len(members), 3)
	testutil.Equal(t, "majority", members.majority(), 2)

	s.isolate(3)
	before := len(s.acked)
	s.write()
	s.deliverAll()
	testutil.Equal(t, "confirmed without the third", len(s.acked), before+1)

	leader := s.leader()
	_, err := leader.core.Remove(3)
	testutil.NoError(t, err)
	s.work(leader)
	s.deliverAll()
	testutil.Equal(t, "members after the removal", len(s.leader().core.Status().Members), 2)
	s.settle()
}

// A member that moves to another address keeps its vote.
func TestAddressOfAMemberChanges(t *testing.T) {
	s := quietSim(t, 3)
	leader := s.leader()
	_, err := leader.core.SetAddress(2, "new")
	testutil.NoError(t, err)
	s.work(leader)
	s.deliverAll()
	for id, n := range s.nodes {
		member, _ := n.core.Status().Members.Find(2)
		if want := (Member{ID: 2, Addr: "new"}); member != want {
			t.Errorf("node %d has the member %+v, want %+v", id, member, want)
		}
		testutil.Equal(t, "members", len(n.core.Status().Members), 3)
	}
	s.settle()
}

func TestInvalidMemberChangesAreRefused(t *testing.T) {
	s := quietSim(t, 3)
	leader := s.leader()
	before := leader.core.Status()
	follower := s.nodes[leader.id%3+1].core
	add := func(c *Core, id uint64, addr string) error {
		_, err := c.AddLearner(id, addr)
		return err
	}
	change := func(_ Position, err error) error { return err }
	for name, err := range map[string]error{
		"add a member":          add(leader.core, 2, "sim"),
		"add without an ID":     add(leader.core, 0, "sim"),
		"add without address":   add(leader.core, 4, ""),
		"move an unknown":       change(leader.core.SetAddress(9, "new")),
		"move to no address":    change(leader.core.SetAddress(2, "")),
		"promote a voter":       change(leader.core.Promote(2)),
		"promote an unknown":    change(leader.core.Promote(9)),
		"remove an unknown":     change(leader.core.Remove(9)),
		"remove the leader":     change(leader.core.Remove(leader.id)),
		"transfer to itself":    leader.core.Transfer(leader.id),
		"transfer to a unknown": leader.core.Transfer(9),
	} {
		if !errors.Is(err, ErrInvalidChange) {
			t.Errorf("%s = %v, want ErrInvalidChange", name, err)
		}
	}
	// Another node knows only old members, so it must not judge the change.
	for name, err := range map[string]error{
		"add": add(follower, 2, "sim"), "promote": change(follower.Promote(9)), "remove": change(follower.Remove(follower.options.ID)),
	} {
		if !errors.Is(err, ErrNotLeader) {
			t.Errorf("%s on a follower = %v, want ErrNotLeader", name, err)
		}
	}
	after := leader.core.Status()
	testutil.Equal(t, "last entry", after.Last, before.Last)
	testutil.Equal(t, "same members", slices.Equal(after.Members, before.Members), true)

	testutil.NoError(t, add(leader.core, 4, "sim"))
	if err := add(leader.core, 5, "sim"); !errors.Is(err, ErrChangePending) {
		t.Errorf("second change at once = %v, want ErrChangePending", err)
	}
	testutil.Equal(t, "members after the refusal", len(leader.core.Status().Members), 4)
}

// A crash can take back what is not on the disk yet. So a vote, a confirmation
// and an entry of the node itself count only after Stored.
func TestOwnVoteCountsOnlyFromDisk(t *testing.T) {
	core := newSim(t, 1, 1).nodes[1].core
	for core.role == Follower {
		core.Tick()
	}
	core.Take()
	testutil.Equal(t, "leader before the vote is stored", core.role == Leader, false)
	core.Stored()
	testutil.Equal(t, "leader after the vote is stored", core.role == Leader, true)
}

func TestLeaderEntryCountsOnlyFromDisk(t *testing.T) {
	s := quietSim(t, 3)
	leader := s.leader()
	before := leader.core.commit
	position, err := leader.core.Propose([]byte("x"))
	testutil.NoError(t, err)
	leader.core.Take()
	leader.core.Step(Message{Kind: MsgAppendReply, From: leader.id%3 + 1, To: leader.id, Term: leader.core.hard.Term, Prev: position})
	testutil.Equal(t, "commit with one stored copy", leader.core.commit, before)
	leader.core.Stored()
	testutil.Equal(t, "commit with two stored copies", leader.core.commit, position.Index)
}

func TestFollowerAppliesOnlyFromDisk(t *testing.T) {
	s := quietSim(t, 3)
	leader := s.leader()
	follower := s.nodes[leader.id%3+1]
	last := follower.core.log.last()
	term := leader.core.hard.Term
	follower.core.Step(Message{
		Kind: MsgAppend, From: leader.id, To: follower.id, Term: term, Prev: last, Commit: last.Index + 1,
		Entries: []Entry{{Index: last.Index + 1, Term: term, Data: []byte("x")}},
	})
	follower.core.Take()
	testutil.Equal(t, "entries to apply before the sync", len(follower.core.Committed(last.Index, 100)), 0)
	follower.core.Stored()
	testutil.Equal(t, "entries to apply after the sync", len(follower.core.Committed(last.Index, 100)), 1)
}

// newCore returns node 1 of three with the entries 2 and 3 of term 2, which it
// does not know to be committed.
func newCore(t *testing.T, learner bool) *Core {
	t.Helper()
	members := Members{{ID: 1, Addr: "a", Learner: learner}, {ID: 2, Addr: "b"}, {ID: 3, Addr: "c"}}
	core, err := NewCore(
		Options{ID: 1, ElectionTicks: 10, HeartbeatTicks: 2, MaxMessageBytes: 100, MaxInFlight: 4, Rand: rand.New(rand.NewPCG(1, 1))},
		&Stored{
			HardState: HardState{Term: 2}, Base: Position{Index: 1, Term: 1}, Members: members,
			Entries: []Entry{entry(2, 2, "a"), entry(3, 2, "b")}, Applied: Position{Index: 1, Term: 1}, AppliedMembers: members,
		})
	testutil.NoError(t, err)
	return core
}

// An entry of an earlier term can still be replaced by a later leader, although
// a majority has it. It counts only together with an entry of the present term.
func TestEntryOfEarlierTermNeedsNewEntry(t *testing.T) {
	core := newCore(t, false)
	for core.role == Follower {
		core.Tick()
	}
	core.Step(Message{Kind: MsgPreVoteReply, From: 2, Term: 3})
	core.Take()
	core.Stored()
	core.Step(Message{Kind: MsgVoteReply, From: 2, Term: 3})
	testutil.Equal(t, "leader", core.role == Leader, true)
	core.Take()
	core.Stored()

	core.Step(Message{Kind: MsgAppendReply, From: 2, Term: 3, Prev: Position{Index: 3, Term: 2}})
	testutil.Equal(t, "commit with the old entries on two nodes", core.commit, 1)
	core.Step(Message{Kind: MsgAppendReply, From: 2, Term: 3, Prev: Position{Index: 4, Term: 3}})
	testutil.Equal(t, "commit with the new entry on two nodes", core.commit, 4)
}

// A node can have confirmed entries after the position of the data that it gets.
// If it dropped them, a confirmed write could be lost.
func TestDataDoesNotReplaceConfirmedEntries(t *testing.T) {
	core := newCore(t, false)
	testutil.Equal(t, "data at an entry of the log", core.NeedsData(Position{Index: 2, Term: 2}), false)
	testutil.Equal(t, "last entry", core.log.last(), Position{Index: 3, Term: 2})
	testutil.Equal(t, "commit", core.commit, 2)
	testutil.Equal(t, "data of another history", core.NeedsData(Position{Index: 3, Term: 1}), true)
	testutil.Equal(t, "data after the log", core.NeedsData(Position{Index: 9, Term: 2}), true)
}

// A member can have a vote and not know it yet. When the leader is gone, the
// candidate can need the answer of this member.
func TestMemberWithoutVoteAnswersCandidate(t *testing.T) {
	core := newCore(t, true)
	core.Step(Message{Kind: MsgHeartbeat, From: 2, Term: 2})
	core.Take()
	for range 2 * core.options.ElectionTicks {
		core.Tick()
	}
	for range 2 * core.options.ElectionTicks {
		core.Tick()
		core.Step(Message{Kind: MsgPreVote, From: 3, Term: 3, Prev: Position{Index: 3, Term: 2}})
		messages := core.Take().Messages
		if len(messages) != 1 || messages[0].Kind != MsgPreVoteReply || messages[0].Reject {
			t.Fatalf("answers to a candidate = %+v, want one vote", messages)
		}
	}
}

// Data that is older than the log cannot be brought up to date from it.
func TestNewCoreRefusesDataBehindLog(t *testing.T) {
	stored := &Stored{HardState: HardState{Term: 2}, Base: Position{Index: 5, Term: 2}, Applied: Position{Index: 4, Term: 2}}
	if _, err := NewCore(Options{ID: 1, ElectionTicks: 1}, stored); err == nil {
		t.Error("NewCore accepted data that misses an entry")
	}
}
