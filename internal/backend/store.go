package backend

import (
	"context"
	"errors"
	"fmt"
	"sync"

	"github.com/KilimcininKorOglu/oba/internal/replica"
	"github.com/KilimcininKorOglu/oba/internal/schema"
	"github.com/KilimcininKorOglu/oba/internal/storage"
	"github.com/KilimcininKorOglu/oba/internal/storage/engine"
	"github.com/KilimcininKorOglu/oba/internal/storage/stream"
)

// Store is the database. *replica.Store implements it, for a single server and
// for a cluster. Data gives no way to write, so every change goes through the
// replicated log. A change that a client asks for goes through Submit, which
// works on every server. The Writer is for the work of the leader itself.
type Store interface {
	replica.Writer
	Data() storage.Reader
	Submit(ctx context.Context, kind string, change []byte) (reply []byte, err error)
	Try(fn func(tx any, do func(replica.Operation) error) error) error
	ReadHistory(fn func(tx any, history replica.History) error) error
	Handle(kind string, service replica.Service)
	Value(name string) ([]byte, bool, error)
	Login(key schema.Key) ([]byte, error)
	Logins() (map[schema.Key][]byte, error)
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
	replica.BelowAlias:  ErrAliasParent,
}

// view runs fn in a read transaction. Errors of fn are returned unchanged.
func (b *ObaBackend) view(fn func(txn any) error) error {
	if b.txn != nil {
		return fn(b.txn)
	}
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

	mu   sync.Mutex
	next chan struct{} // Closes at the next change
}

// NewChangeFeed returns a feed without watchers.
func NewChangeFeed() *ChangeFeed {
	return &ChangeFeed{Broker: stream.NewBroker(), next: make(chan struct{})}
}

// Next returns a channel that closes at the next change of any kind.
func (f *ChangeFeed) Next() <-chan struct{} {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.next
}

// Wake tells everyone who waits for Next that something changed.
func (f *ChangeFeed) Wake() {
	f.mu.Lock()
	defer f.mu.Unlock()
	close(f.next)
	f.next = make(chan struct{})
}

// Changed implements replica.Listener.
func (f *ChangeFeed) Changed(changes replica.Changes) {
	defer f.Wake()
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
	defer f.Wake()
	if f.OnReplace != nil {
		f.OnReplace()
	}
}
