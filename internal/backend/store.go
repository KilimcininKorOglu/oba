package backend

import (
	"context"
	"errors"
	"fmt"

	"github.com/KilimcininKorOglu/oba/internal/replica"
	"github.com/KilimcininKorOglu/oba/internal/storage"
	"github.com/KilimcininKorOglu/oba/internal/storage/engine"
	"github.com/KilimcininKorOglu/oba/internal/storage/stream"
)

// Store is the database. *replica.Store implements it, for a single server and
// for a cluster. Data gives no way to write, so every change goes through the
// replicated log.
type Store interface {
	Data() storage.Reader
	Write(ctx context.Context, name string, build func() (replica.Operation, error)) error
	WriteTree(ctx context.Context, build func() (replica.Operation, error)) error
	Value(name string) ([]byte, bool, error)
	Login(dn string) ([]byte, error)
	Logins() (map[string][]byte, error)
}

// ErrBelowItself is returned when an entry would move below itself.
var ErrBelowItself = errors.New("backend: an entry cannot move below itself")

// errUnchanged ends a write that has nothing to change.
var errUnchanged = errors.New("backend: nothing to change")

// refusals maps the answers of the replicated log to backend errors.
var refusals = map[replica.Refusal]error{
	replica.NotFound:    ErrEntryNotFound,
	replica.Exists:      ErrEntryExists,
	replica.NoParent:    ErrNoParent,
	replica.HasChildren: ErrNotAllowedOnNonLeaf,
	replica.UIDTaken:    engine.ErrUIDNotUnique,
	replica.TooLarge:    fmt.Errorf("%w: %w", engine.ErrEntryTooLarge, replica.TooLarge),
	replica.InvalidDN:   ErrInvalidDN,
	replica.BelowItself: ErrBelowItself,
}

// backendError returns the backend error for a refusal and every other error
// unchanged.
func backendError(err error) error {
	if refusal, ok := errors.AsType[replica.Refusal](err); ok && refusals[refusal] != nil {
		return refusals[refusal]
	}
	if errors.Is(err, errUnchanged) {
		return nil
	}
	return err
}

// write changes the entry dn. Build reads the entry and returns the operation,
// and no other write of the entry comes in between.
func (b *ObaBackend) write(dn string, build func() (replica.Operation, error)) error {
	return backendError(b.store.Write(context.Background(), dn, build))
}

// writtenDN returns the spelling under which dn is stored, or ErrInvalidDN. The
// access rules must use an equal one.
func writtenDN(dn string) (string, error) {
	canonical, err := replica.CanonicalDN(dn)
	if err != nil {
		return "", ErrInvalidDN
	}
	return canonical, nil
}

// view runs fn in a read transaction. Errors of fn are returned unchanged.
func (b *ObaBackend) view(fn func(txn any) error) error {
	txn, err := b.data.Begin()
	if err != nil {
		return wrapStorageError(err)
	}
	err = fn(txn)
	if endErr := b.data.Rollback(txn); endErr != nil {
		return errors.Join(err, wrapStorageError(endErr))
	}
	return err
}

// ChangeFeed gives the changes of the database to the clients that watch it. It
// implements replica.Listener, so it also sends the changes that came from
// another server.
type ChangeFeed struct {
	*stream.Broker

	// OnValue is called with the name of each changed value and must not block.
	OnValue func(name string)

	// OnReplace is called when the whole content is new and must not block.
	OnReplace func()
}

// NewChangeFeed returns a feed without watchers.
func NewChangeFeed() *ChangeFeed { return &ChangeFeed{Broker: stream.NewBroker()} }

// Changed implements replica.Listener.
func (f *ChangeFeed) Changed(changes replica.Changes) {
	for _, event := range changes.Entries {
		f.Publish(event)
	}
	if f.OnValue == nil {
		return
	}
	for _, name := range changes.Values {
		f.OnValue(name)
	}
}

// Replaced implements replica.Listener.
func (f *ChangeFeed) Replaced() {
	if f.OnReplace != nil {
		f.OnReplace()
	}
}
