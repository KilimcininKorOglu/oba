package consensus

import (
	"fmt"
	"slices"
)

// membersAt holds the members from the entry at index on.
type membersAt struct {
	index   uint64
	members Members
}

// history is the part of the log that a node keeps in memory. The entries up to
// base are no longer in it, because the data of the node contains their effect.
type history struct {
	base    Position
	entries []Entry

	// members starts with the members at base. A change counts from its entry on,
	// also before it is committed.
	members []membersAt
}

func newHistory(base Position, members Members, entries []Entry) (*history, error) {
	h := &history{base: base, members: []membersAt{{index: base.Index, members: members}}}
	for _, entry := range entries {
		if entry.Index != h.last().Index+1 {
			return nil, fmt.Errorf("consensus: entry %d follows entry %d", entry.Index, h.last().Index)
		}
		if err := h.append(entry); err != nil {
			return nil, err
		}
	}
	return h, nil
}

func (h *history) last() Position {
	if len(h.entries) == 0 {
		return h.base
	}
	entry := h.entries[len(h.entries)-1]
	return Position{Index: entry.Index, Term: entry.Term}
}

// term returns the term of an entry. It is unknown for an entry before base and
// after the last one.
func (h *history) term(index uint64) (uint64, bool) {
	if index == h.base.Index {
		return h.base.Term, true
	}
	if index < h.base.Index || index > h.last().Index {
		return 0, false
	}
	return h.entries[index-h.base.Index-1].Term, true
}

func (h *history) contains(p Position) bool {
	term, known := h.term(p.Index)
	return known && term == p.Term
}

// append adds the next entry.
func (h *history) append(entry Entry) error {
	if entry.Kind == EntryMembers {
		members, err := decodeMembers(entry.Data)
		if err != nil {
			return err
		}
		h.members = append(h.members, membersAt{index: entry.Index, members: members})
	}
	h.entries = append(h.entries, entry)
	return nil
}

// cut removes the entries from index on.
func (h *history) cut(index uint64) {
	// Messages can still hold the old entries, so the next append must copy.
	h.entries = slices.Clip(h.entries[:index-h.base.Index-1])
	for h.members[len(h.members)-1].index >= index {
		h.members = h.members[:len(h.members)-1]
	}
}

// compact forgets the entries up to index.
func (h *history) compact(index uint64) {
	term, known := h.term(index)
	if !known || index == h.base.Index {
		return
	}
	h.entries = slices.Clone(h.entries[index-h.base.Index:])
	h.base = Position{Index: index, Term: term}
	for len(h.members) > 1 && h.members[1].index <= index {
		h.members = h.members[1:]
	}
}

// current returns the latest members, and the index of their entry.
func (h *history) current() membersAt {
	return h.members[len(h.members)-1]
}

// membersOf returns the members that counted at index.
func (h *history) membersOf(index uint64) Members {
	members := h.members[0].members
	for _, change := range h.members[1:] {
		if change.index <= index {
			members = change.members
		}
	}
	return members
}

// between returns the entries after one index up to another one, with at most
// maxBytes of data but at least one entry.
func (h *history) between(after, upTo uint64, maxBytes int) []Entry {
	upTo = min(upTo, h.last().Index)
	if after < h.base.Index || after >= upTo {
		return nil
	}
	entries := h.entries[after-h.base.Index : upTo-h.base.Index]
	size := 0
	for i, entry := range entries {
		size += len(entry.Data)
		if i > 0 && size > maxBytes {
			return slices.Clip(entries[:i])
		}
	}
	return slices.Clip(entries)
}

// lastAtOrBelow returns the last entry up to index whose term is not above
// term. Two logs agree at most up to such an entry. When the log no longer holds
// it, the result is before base.
func (h *history) lastAtOrBelow(index, term uint64) Position {
	index = min(index, h.last().Index)
	for index > 0 {
		own, known := h.term(index)
		if !known || own <= term {
			return Position{Index: index, Term: own}
		}
		index--
	}
	return Position{}
}
