package consensus

// currency tells if the data of a node is up to date. A node under load is always
// a few entries behind, so it does not have to reach the newest confirmed entry.
// It must reach each entry that it aims at within one election timeout.
type currency struct {
	current bool
	target  uint64 // 0 before the leader named its last confirmed entry
	ticks   int    // since the target was set
}

func (c *currency) tick() { c.ticks++ }

// update takes the present state. Confirmed is the last entry that the leader
// confirmed, as far as this node knows.
func (c *currency) update(following bool, applied, confirmed uint64, limit int) {
	if !following {
		*c = currency{}
		return
	}
	if c.target == 0 || applied >= c.target {
		c.current = c.target != 0
		c.target, c.ticks = confirmed, 0
	}
	switch {
	case c.target != 0 && applied >= c.target:
		c.current = true
	case c.ticks > limit:
		c.current = false
	}
}
