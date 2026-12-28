package consensus

import (
	"fmt"
	"maps"
	"math/rand/v2"
	"slices"
	"testing"
)

// The simulation runs a whole cluster in one goroutine. One seed decides every
// event: which message arrives, is lost, late or repeated, who crashes and when.
// So each failure can be repeated.

// simData is the data of a node: the applied commands in their order.
type simData struct {
	applied Position
	members Members
	values  []string
}

func (d *simData) clone() simData {
	return simData{applied: d.applied, members: d.members, values: slices.Clone(d.values)}
}

type simNode struct {
	id   uint64
	core *Core // nil while the node is down

	// file is the log file, in the real format, and diskData the data. Both
	// survive a crash. A node writes its data without a sync, so diskData can be
	// older than data.
	file     []byte
	salt     logSalt
	diskData simData
	data     simData

	busy int // Steps for which a slow disk stops the node
}

// simMessage is a message on its way. A snapshot carries the data.
type simMessage struct {
	Message
	data simData
}

type sim struct {
	t     *testing.T
	seed  uint64
	rand  *rand.Rand
	nodes map[uint64]*simNode
	wire  []simMessage

	cut    map[[2]uint64]bool // Pairs that cannot reach each other
	chaos  bool
	nextID uint64
	writes int

	leaders map[uint64]uint64 // Term to leader
	history map[uint64]string // Index to the applied command, on any node
	acked   map[uint64]string // Index to the command that a client got a success for
	waiting map[Position]string
}

const simStart = 1 // Every cluster starts with this position.

func newSim(t *testing.T, seed uint64, size int) *sim {
	s := &sim{
		t:       t,
		seed:    seed,
		rand:    rand.New(rand.NewPCG(seed, 1)),
		nodes:   make(map[uint64]*simNode),
		cut:     make(map[[2]uint64]bool),
		leaders: make(map[uint64]uint64),
		history: make(map[uint64]string),
		acked:   make(map[uint64]string),
		waiting: make(map[Position]string),
	}
	var members Members
	for range size {
		s.nextID++
		members = append(members, Member{ID: s.nextID, Addr: "sim"})
	}
	start := simData{applied: Position{Index: simStart, Term: simStart}, members: members}
	for _, member := range members {
		s.addNode(member.ID, start)
	}
	return s
}

func (s *sim) failf(format string, args ...any) {
	s.t.Helper()
	s.t.Fatalf("seed %d: %s", s.seed, fmt.Sprintf(format, args...))
}

func (s *sim) addNode(id uint64, start simData) {
	n := &simNode{id: id, diskData: start.clone()}
	s.replaceLog(n, &Stored{HardState: HardState{Term: start.applied.Term}, Base: start.applied, Members: start.members})
	s.nodes[id] = n
	s.start(n)
}

func (s *sim) replaceLog(n *simNode, stored *Stored) {
	var err error
	if n.file, n.salt, err = newLogFile(stored); err != nil {
		s.failf("write the log of node %d: %v", n.id, err)
	}
}

// start starts a node from its disk.
func (s *sim) start(n *simNode) {
	n.data = n.diskData.clone()
	stored, _, torn, err := readLogFile(n.file)
	if err != nil {
		s.failf("read the log of node %d: %v", n.id, err)
	}
	stored.Applied, stored.AppliedMembers = n.data.applied, n.data.members
	core, err := NewCore(Options{
		ID: n.id, ElectionTicks: 10, HeartbeatTicks: 2, MaxMessageBytes: 40, MaxInFlight: 4, Rand: s.rand,
	}, stored)
	if err != nil {
		s.failf("start node %d: %v", n.id, err)
	}
	n.core = core
	if torn || core.log.base != stored.Base {
		s.replaceLog(n, core.Disk())
	}
}

func (s *sim) crash(n *simNode) { n.core, n.busy = nil, 0 }

// maybeCrash crashes the node now and then. It tells if it did.
func (s *sim) maybeCrash(n *simNode) bool {
	if !s.chaos || s.rand.IntN(400) != 0 {
		return false
	}
	s.crash(n)
	return true
}

// work does what the core asks for, with a possible crash between any steps.
func (s *sim) work(n *simNode) {
	for n.core != nil {
		s.noteLeader(n)
		work := n.core.Take()
		if work.Empty() {
			break
		}
		if work.HardState == nil {
			work.Messages = slices.DeleteFunc(work.Messages, func(m Message) bool {
				if m.Kind == MsgAppend {
					s.post(n, m)
				}
				return m.Kind == MsgAppend
			})
		}
		if !s.store(n, &work) || s.maybeCrash(n) {
			return
		}
		for _, m := range work.Messages {
			s.post(n, m)
		}
		n.core.Stored()
	}
	if n.core != nil {
		s.apply(n) // A message can commit entries without any other work.
	}
}

// store writes the work to the log. In a crash only a part of the record gets to
// the disk, and store returns false.
func (s *sim) store(n *simNode, work *Work) bool {
	if work.HardState == nil && len(work.Entries) == 0 {
		return true
	}
	record, err := n.salt.record(len(n.file), logChange(work))
	if err != nil {
		s.failf("write the log of node %d: %v", n.id, err)
	}
	if s.maybeCrash(n) {
		clear(record[s.rand.IntN(len(record)+1):])
		n.file = append(n.file, record[:s.rand.IntN(len(record)+1)]...)
		return false
	}
	n.file = append(n.file, record...)
	return true
}

func (s *sim) noteLeader(n *simNode) {
	status := n.core.Status()
	if status.Role != Leader {
		return
	}
	if other, exists := s.leaders[status.Term]; exists && other != n.id {
		s.failf("nodes %d and %d both lead term %d", other, n.id, status.Term)
	}
	s.leaders[status.Term] = n.id
}

// apply applies the committed entries and now and then syncs the data and
// shortens the log.
func (s *sim) apply(n *simNode) {
	for _, entry := range n.core.Committed(n.data.applied.Index, 1<<20) {
		value := fmt.Sprintf("%d/%d/%s", entry.Term, entry.Kind, entry.Data)
		if known, exists := s.history[entry.Index]; exists && known != value {
			s.failf("node %d applied %q at %d, another node %q", n.id, value, entry.Index, known)
		}
		s.history[entry.Index] = value
		n.data.values = append(n.data.values, value)
		n.data.applied = Position{Index: entry.Index, Term: entry.Term}
		if entry.Kind == EntryMembers {
			members, err := decodeMembers(entry.Data)
			if err != nil {
				s.failf("members at %d: %v", entry.Index, err)
			}
			n.data.members = members
		}
		if command, exists := s.waiting[n.data.applied]; exists {
			s.acked[entry.Index] = command
			delete(s.waiting, n.data.applied)
		}
	}
	if s.rand.IntN(10) == 0 {
		n.diskData = n.data.clone()
	}
	if s.rand.IntN(20) == 0 {
		n.core.Compact(n.diskData.applied.Index)
		s.replaceLog(n, n.core.Disk())
	}
}

// post puts a message on the wire, or loses it.
func (s *sim) post(n *simNode, m Message) {
	message := simMessage{Message: m}
	if m.Kind == MsgSnapshot {
		message.data = n.data.clone()
		lost := s.cut[pair(m.From, m.To)] || s.chaos && s.rand.IntN(3) == 0
		if lost {
			n.core.SnapshotDone(m.To, 0)
			return
		}
		n.core.SnapshotDone(m.To, message.data.applied.Index)
	}
	if s.cut[pair(m.From, m.To)] || s.chaos && s.rand.IntN(15) == 0 {
		return
	}
	s.wire = append(s.wire, message)
	if s.chaos && s.rand.IntN(30) == 0 {
		s.wire = append(s.wire, message)
	}
}

func pair(a, b uint64) [2]uint64 { return [2]uint64{min(a, b), max(a, b)} }

// deliver hands one message over. In chaos the messages overtake each other.
func (s *sim) deliver() {
	i := 0
	if s.chaos {
		i = s.rand.IntN(len(s.wire))
	}
	m := s.wire[i]
	n := s.nodes[m.To]
	if n.busy > 0 {
		n.busy--
		return
	}
	s.wire = slices.Delete(s.wire, i, i+1)
	if n.core == nil || s.cut[pair(m.From, m.To)] {
		return
	}
	n.core.Step(m.Message)
	if m.Kind == MsgSnapshot {
		s.install(n, m.data)
	}
	s.work(n)
}

// install replaces the data of a node and then its log. It can crash between.
func (s *sim) install(n *simNode, data simData) {
	if !n.core.NeedsData(data.applied) {
		return
	}
	// The term of the message must be on the disk before the data of that term.
	work := n.core.Take()
	if !s.store(n, &work) {
		return
	}
	n.core.Stored()

	n.data, n.diskData = data.clone(), data.clone()
	if s.chaos && s.rand.IntN(4) == 0 {
		s.crash(n)
		return
	}
	n.core.Restore(data.applied, data.members)
	s.replaceLog(n, n.core.Disk())
}

func (s *sim) tick() {
	for _, id := range slices.Sorted(maps.Keys(s.nodes)) {
		if n := s.nodes[id]; n.core != nil {
			n.core.Tick()
			s.work(n)
		}
	}
}

func (s *sim) leader() *simNode {
	var leader *simNode
	for _, id := range slices.Sorted(maps.Keys(s.nodes)) {
		n := s.nodes[id]
		if n.core != nil && n.core.role == Leader && (leader == nil || n.core.hard.Term > leader.core.hard.Term) {
			leader = n
		}
	}
	return leader
}

func (s *sim) write() {
	leader := s.leader()
	if leader == nil {
		return
	}
	s.writes++
	command := fmt.Sprintf("write %d", s.writes)
	if position, err := leader.core.Propose([]byte(command)); err == nil {
		s.waiting[position] = command
	}
	s.work(leader)
}

// changeMembers makes a random change that the present members allow.
func (s *sim) changeMembers() {
	leader := s.leader()
	if leader == nil {
		return
	}
	members := leader.core.log.current().members
	member := members[s.rand.IntN(len(members))]
	// The leader refuses a change that comes too early, so an error is normal.
	var err error
	switch choice := s.rand.IntN(4); {
	case member.Learner:
		_, err = leader.core.Promote(member.ID)
	case choice == 0:
		err = leader.core.Transfer(member.ID)
	case choice == 1 && members.majority() > 1:
		_, err = leader.core.Remove(member.ID)
	case len(members) < 6:
		err = s.addMember(leader)
	}
	if err == nil {
		s.work(leader)
	}
}

func (s *sim) addMember(leader *simNode) error {
	if _, err := leader.core.AddLearner(s.nextID+1, "sim"); err != nil {
		return err
	}
	s.nextID++
	s.addNode(s.nextID, simData{})
	return nil
}

// disturb crashes, restarts, slows down and separates nodes.
func (s *sim) disturb() {
	ids := slices.Sorted(maps.Keys(s.nodes))
	n := s.nodes[ids[s.rand.IntN(len(ids))]]
	other := ids[s.rand.IntN(len(ids))]
	switch s.rand.IntN(6) {
	case 0:
		s.crash(n)
	case 1, 2:
		if n.core == nil {
			s.start(n)
		}
	case 3:
		n.busy = s.rand.IntN(40)
	case 4:
		s.cut[pair(n.id, other)] = true
	case 5:
		clear(s.cut)
	}
}

func (s *sim) step() {
	switch event := s.rand.IntN(100); {
	case event < 70 && len(s.wire) > 0:
		s.deliver()
	case event < 90:
		s.tick()
	case event < 97:
		s.write()
	case event == 97:
		s.changeMembers()
	case s.chaos:
		s.disturb()
	}
}

// settle ends all disturbances and checks that the cluster recovers: it must
// take a new write and bring it, and every confirmed one, to all members.
func (s *sim) settle() {
	s.chaos = false
	clear(s.cut)
	for _, id := range slices.Sorted(maps.Keys(s.nodes)) {
		s.nodes[id].busy = 0
		if s.nodes[id].core == nil {
			s.start(s.nodes[id])
		}
	}
	for range 60 {
		s.tick()
		s.deliverAll()
	}
	before := len(s.acked)
	s.write()
	for range 30 {
		s.deliverAll()
		s.tick()
	}
	s.deliverAll()
	if len(s.acked) == before {
		s.failf("the cluster takes no write after the disturbances")
	}
	s.compare()
}

// deliverAll delivers messages until the nodes are quiet. Nodes that answer each
// other forever would keep a real cluster busy without any progress.
func (s *sim) deliverAll() {
	for range 100_000 {
		if len(s.wire) == 0 {
			return
		}
		s.deliver()
	}
	s.failf("the nodes never stop talking, last message: %+v", s.wire[len(s.wire)-1].Message)
}

func (s *sim) compare() {
	leader := s.leader()
	for index, command := range s.acked {
		if got := s.history[index]; got[len(got)-len(command):] != command {
			s.failf("the confirmed %q is missing at %d: %q", command, index, got)
		}
	}
	for _, member := range leader.core.log.current().members {
		n := s.nodes[member.ID]
		if n.data.applied != leader.data.applied || !slices.Equal(n.data.values, leader.data.values) {
			s.failf("node %d is at %v with %d commands, the leader at %v with %d", n.id, n.data.applied, len(n.data.values),
				leader.data.applied, len(leader.data.values))
		}
	}
	if got, want := uint64(len(leader.data.values)), leader.data.applied.Index-simStart; got != want {
		s.failf("the leader applied %d entries up to %d", got, leader.data.applied.Index)
	}
}

// TestSimulatedFailures is the proof of the algorithm: no confirmed write is
// lost, no term has two leaders, all nodes apply the same commands, and the
// cluster recovers.
func TestSimulatedFailures(t *testing.T) {
	for _, size := range []int{1, 2, 3, 5} {
		t.Run(fmt.Sprintf("%d nodes", size), func(t *testing.T) {
			t.Parallel()
			confirmed := 0
			for seed := range uint64(400) {
				s := newSim(t, seed, size)
				s.chaos = true
				for range 3000 {
					s.step()
				}
				s.settle()
				confirmed += len(s.acked)
			}
			t.Logf("%d confirmed writes", confirmed)
			if confirmed < 400*20 {
				t.Errorf("only %d writes were confirmed, so the simulation proves little", confirmed)
			}
		})
	}
}
