package replica

import (
	"errors"
	"fmt"

	"github.com/KilimcininKorOglu/oba/internal/storage/engine"
)

// Refusal is the reason why the servers did not apply a command. It is an error,
// except for Accepted.
type Refusal byte

// The refusals are part of the stored data, so none changes its number.
const (
	Accepted    Refusal = iota // The command was applied.
	NotFound                   // The entry does not exist.
	Exists                     // An entry with the DN exists.
	NoParent                   // The parent of the new DN does not exist.
	HasChildren                // An entry with children cannot be deleted.
	UIDTaken                   // Another user has the uid.
	TooLarge                   // The entry or the moved tree is over a limit.
	InvalidDN                  // The DN cannot be read.
	BelowItself                // An entry cannot move below itself.
	BelowAlias                 // An alias has no entries below it.
	endOfRefusals
)

var refusalTexts = [endOfRefusals]string{
	Accepted:    "accepted",
	NotFound:    "the entry does not exist",
	Exists:      "the entry already exists",
	NoParent:    "the parent entry does not exist",
	HasChildren: "the entry has children",
	UIDTaken:    "the uid belongs to another user",
	TooLarge: fmt.Sprintf("too large: a DN can have %d bytes, an entry or a moved tree %d MB",
		engine.MaxDNSize, engine.MaxEntrySize>>20),
	InvalidDN:   "the DN is invalid",
	BelowItself: "an entry cannot move below itself",
	BelowAlias:  "an alias has no entries below it",
}

func (r Refusal) Error() string {
	if !r.Known() {
		return fmt.Sprintf("refusal %d", byte(r))
	}
	return refusalTexts[r]
}

// Known tells if this version knows the refusal.
func (r Refusal) Known() bool { return r < endOfRefusals }

// Err returns nil for an accepted command and the refusal for all others.
func (r Refusal) Err() error {
	if r == Accepted {
		return nil
	}
	return r
}

// refusalOf tells if an error comes from the data of the command, so that each
// server gets the same one. Any other error is a failure of this server.
func refusalOf(err error) (Refusal, bool) {
	if refusal, ok := errors.AsType[Refusal](err); ok {
		return refusal, true
	}
	switch {
	case errors.Is(err, engine.ErrUIDNotUnique):
		return UIDTaken, true
	case errors.Is(err, engine.ErrEntryTooLarge):
		return TooLarge, true
	}
	return Accepted, false
}
