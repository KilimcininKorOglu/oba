package consensus

// campaign asks for votes. As a PreCandidate the node only asks if it could win,
// and starts no new term.
func (c *Core) campaign(role Role, force bool) {
	term, kind := c.hard.Term+1, MsgPreVote
	c.role = role
	c.leader = 0
	c.votes = map[uint64]bool{c.options.ID: true}
	if role == Candidate {
		kind = MsgVote
		clear(c.votes) // Stored adds the own vote.
		c.setHardState(HardState{Term: term, Vote: c.options.ID})
		c.resetTimeout()
	}
	for _, member := range c.log.current().members {
		if member.ID != c.options.ID && !member.Learner {
			c.send(Message{Kind: kind, To: member.ID, Term: term, Prev: c.log.last(), Force: force})
		}
	}
	c.decideElection(force)
}

// answerVote votes for a candidate whose log has everything that this one has.
func (c *Core) answerVote(m Message) {
	kind := MsgVoteReply
	free := c.hard.Vote == m.From || c.hard.Vote == 0 && c.leader == 0
	if m.Kind == MsgPreVote {
		if c.hasLeader() {
			return
		}
		kind = MsgPreVoteReply
		free = m.Term > c.hard.Term
	}

	last := c.log.last()
	complete := m.Prev.Term > last.Term || m.Prev.Term == last.Term && m.Prev.Index >= last.Index
	if !free || !complete {
		c.send(Message{Kind: kind, To: m.From, Reject: true})
		return
	}
	if m.Kind == MsgVote {
		c.setHardState(HardState{Term: m.Term, Vote: m.From})
		c.resetTimeout()
	}
	c.send(Message{Kind: kind, To: m.From, Term: m.Term})
}

// countVote takes the answer to a request for a vote.
func (c *Core) countVote(m Message) {
	waiting := c.role == PreCandidate && m.Kind == MsgPreVoteReply || c.role == Candidate && m.Kind == MsgVoteReply
	if !waiting {
		return
	}
	c.votes[m.From] = !m.Reject
	c.decideElection(false)
}

// decideElection ends the election when a majority agreed or refused.
func (c *Core) decideElection(force bool) {
	members := c.log.current().members
	granted, refused := 0, 0
	for id, yes := range c.votes {
		switch {
		case !members.isVoter(id):
		case yes:
			granted++
		default:
			refused++
		}
	}
	switch {
	case granted >= members.majority() && c.role == PreCandidate:
		c.campaign(Candidate, force)
	case granted >= members.majority():
		c.becomeLeader()
	case refused >= members.majority():
		c.becomeFollower(c.hard.Term, 0)
	}
}
