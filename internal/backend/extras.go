package backend

import (
	"bytes"
	"encoding/gob"
	"errors"
	"fmt"

	"github.com/KilimcininKorOglu/oba/internal/filter"
	"github.com/KilimcininKorOglu/oba/internal/replica"
	"github.com/KilimcininKorOglu/oba/internal/schema"
	"github.com/KilimcininKorOglu/oba/internal/storage"
)

// ErrAssertionFailed is returned when the assertion of a request is not true for
// its entry.
var ErrAssertionFailed = errors.New("backend: the assertion is not true")

// Extras are what a client asks for besides the operation itself. See "Changes
// with Conditions and Copies" in docs/ldap-design.md.
type Extras struct {
	// Assertion must be true for the entry, or the operation does not run. Nil is
	// always true.
	Assertion *filter.Filter

	Before CopyRequest // The entry before the change
	After  CopyRequest // The entry after the change
}

// CopyRequest asks for a copy of the changed entry.
type CopyRequest struct {
	Wanted     bool
	Attributes []string // As in a search
}

// Copies are the copies that a client asked for, nil for the others.
type Copies struct {
	Before, After *Entry
}

// WithExtras returns a session whose next operation has these extras. A search
// has only the assertion, see AssertOn.
func (s *Session) WithExtras(extras Extras) *Session {
	asking := *s
	asking.extras = extras
	return &asking
}

// Copies returns the copies of the last change. A change that failed has none.
func (s *Session) Copies() Copies { return s.copies }

// AssertOn checks the assertion against the entry dn. Found is false when there is
// no entry that the user may find.
func (s *Session) AssertOn(dn string) (found bool, err error) {
	name, err := s.backend.entryName(dn)
	if err != nil {
		return false, err
	}
	entry, err := s.find(name.Key())
	if err != nil || entry == nil {
		return false, err
	}
	return true, s.assert(entry)
}

// assert returns ErrAssertionFailed unless the assertion is true for the entry. It
// sees what the user may search.
func (s *Session) assert(stored *storage.Entry) error {
	if s.extras.Assertion == nil {
		return nil
	}
	if s.show(stored, s.extras.Assertion, filter.NewEvaluator(s.backend.attributeTypes())) == nil {
		return ErrAssertionFailed
	}
	return nil
}

// begin comes before the change of a stored entry, under its lock.
func (s *Session) begin(stored *storage.Entry) error {
	if err := s.assert(stored); err != nil {
		return err
	}
	if s.extras.Before.Wanted {
		s.copies.Before = s.copyOf(stored, s.extras.Before.Attributes)
	}
	return nil
}

// finish returns the operation with the copies for the client. After is the entry
// that the operation leaves, or nil when it leaves none.
func (s *Session) finish(operation replica.Operation, after *storage.Entry) (replica.Operation, error) {
	if s.extras.After.Wanted && after != nil {
		placed, err := s.backend.placed(after)
		if err != nil {
			return nil, err
		}
		s.copies.After = s.copyOf(placed, s.extras.After.Attributes)
	}
	if s.copies == (Copies{}) {
		return operation, nil
	}
	var reply bytes.Buffer
	if err := gob.NewEncoder(&reply).Encode(s.copies); err != nil {
		return nil, fmt.Errorf("backend: encode the copies of an entry: %w", err)
	}
	return replica.Answered{Operation: operation, Reply: reply.Bytes()}, nil
}

// receive reads what finish wrote on the leader. No reply gives no copies.
func (s *Session) receive(reply []byte) error {
	s.copies = Copies{}
	if len(reply) == 0 {
		return nil
	}
	if err := gob.NewDecoder(bytes.NewReader(reply)).Decode(&s.copies); err != nil {
		return fmt.Errorf("backend: decode the copies of an entry: %w", err)
	}
	return nil
}

// copyOf returns the part of an entry that the user asked for and may read.
func (s *Session) copyOf(stored *storage.Entry, attributes []string) *Entry {
	shown := s.show(stored, nil, nil)
	if shown == nil {
		return NewEntry(stored.DN) // The user knows the name from the request.
	}
	// The leader makes the copy before the change has its place in the log.
	delete(shown.Attributes, replica.ChangeIndexAttribute)
	return s.backend.Select(attributes...).keep(shown)
}

// placed returns the entry with the key and the DN that the database will give it.
// The DN has the spelling of the parent.
func (b *ObaBackend) placed(entry *storage.Entry) (*storage.Entry, error) {
	name, err := b.entryName(entry.DN)
	if err != nil {
		return nil, err
	}
	var above schema.DN
	parent, err := b.getStored(name.Above(1).Key())
	switch {
	case errors.Is(err, ErrEntryNotFound):
		above = name.Above(1) // A top entry, or the database refuses the change.
	case err != nil:
		return nil, err
	default:
		if above, err = b.ParseDN(parent.DN); err != nil {
			return nil, err
		}
	}
	placed := *entry
	placed.Key, placed.DN = name.Key(), name.Lowest(1).Below(above).String()
	return &placed, nil
}
