package consensus

import (
	"fmt"
	"slices"
	"testing"
	"time"

	"github.com/KilimcininKorOglu/oba/internal/testutil"
)

// docs/cluster-design.md, Reads: a load balancer must not use a server that does
// not have the data yet.
func TestNewMemberIsNotCurrentBeforeItHasTheData(t *testing.T) {
	c := newCluster(t, 3)
	var confirmed []string
	for i := range 50 {
		confirmed = append(confirmed, fmt.Sprint(i))
		c.write(confirmed[i])
	}
	node := c.start(4, nil)
	machine := c.machines[4]
	machine.mu.Lock() // The machine takes no data.
	c.change(func(leader *Node) error { return leader.AddMember(t.Context(), 4, "test") })
	c.eventually("the leader reaches the new node", func() bool { return node.Status().Leader != 0 })
	for range 30 {
		if node.Status().Current {
			t.Error("a node without data is current")
			break
		}
		time.Sleep(testHeartbeat)
	}
	machine.mu.Unlock()
	c.eventually("the new node is current", func() bool { return node.Status().Current })
	have := machine.commands()
	for _, command := range confirmed {
		testutil.Equal(t, "the current node has "+command, slices.Contains(have, command), true)
	}
}

func TestMemberThatFallsBehindIsNotCurrent(t *testing.T) {
	c := newCluster(t, 3)
	leader := c.leader()
	id := leader.Status().ID%3 + 1
	node, machine := c.nodes[id], c.machines[id]
	c.eventually("all nodes are current", func() bool {
		for _, n := range c.running() {
			if !n.Status().Current {
				return false
			}
		}
		return true
	})
	machine.mu.Lock()
	c.write("missed")
	c.eventually("the slow node is not current", func() bool { return !node.Status().Current })
	testutil.Equal(t, "the slow node knows the leader", node.Status().Leader != 0, true)
	machine.mu.Unlock()
	c.eventually("the slow node is current again", func() bool { return node.Status().Current })
	testutil.Equal(t, "it has the change", slices.Contains(machine.commands(), "missed"), true)

	c.separate(id)
	c.eventually("the separated node is not current", func() bool { return !node.Status().Current })
}

// A node that was away knows what the others confirmed before it has it. What the
// former leader confirmed says nothing about the next one.
func TestHeartbeatNamesWhatTheNodeMisses(t *testing.T) {
	s := quietSim(t, 3)
	leader := s.leader()
	away := s.nodes[leader.id%3+1]
	s.isolate(away.id)
	for range 5 {
		s.write()
		s.deliverAll()
	}
	have := away.core.commit
	testutil.Equal(t, "the leader confirmed more", leader.core.commit > have, true)
	leader.core.Take()
	for range leader.core.options.HeartbeatTicks {
		leader.core.Tick()
	}
	for _, m := range leader.core.Take().Messages {
		if m.To == away.id && m.Kind == MsgHeartbeat {
			away.core.Step(m)
		}
	}
	testutil.Equal(t, "last confirmed entry of the leader", away.core.leaderCommit, leader.core.commit)
	testutil.Equal(t, "own confirmed entry", away.core.commit, have)

	away.core.becomeFollower(away.core.hard.Term+1, away.id%3+1)
	testutil.Equal(t, "last confirmed entry of a new leader", away.core.leaderCommit, 0)
}

// A node that restarts under load is always some entries behind. This must not
// take it out of service.
func TestMemberUnderLoadStaysCurrent(t *testing.T) {
	var c currency
	c.update(true, 0, 0, 10)
	testutil.Equal(t, "before the first heartbeat", c.current, false)
	c.update(true, 50, 1000, 10)
	testutil.Equal(t, "far behind", c.current, false)
	c.update(true, 1000, 1000, 10)
	testutil.Equal(t, "caught up", c.current, true)
	for i := range uint64(100) {
		c.tick()
		c.update(true, 1000+i*10, 1000+i*10+15, 10)
		testutil.Equal(t, fmt.Sprintf("15 entries behind in round %d", i), c.current, true)
	}
}
