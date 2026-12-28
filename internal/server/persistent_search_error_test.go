package server

import (
	"errors"
	"testing"

	"github.com/KilimcininKorOglu/oba/internal/ber"
	"github.com/KilimcininKorOglu/oba/internal/ldap"
	"github.com/KilimcininKorOglu/oba/internal/storage"
	"github.com/KilimcininKorOglu/oba/internal/storage/stream"
)

// failingIterator returns no entry and an error, as a damaged store does.
type failingIterator struct{}

func (failingIterator) Next() bool            { return false }
func (failingIterator) Entry() *storage.Entry { return nil }
func (failingIterator) Error() error          { return errors.New("page is damaged") }
func (failingIterator) Close()                {}

type failingSearchBackend struct {
	unwatched bool
}

func (b *failingSearchBackend) Watch(stream.WatchFilter) *stream.Subscriber {
	return &stream.Subscriber{ID: 1, Channel: make(chan stream.ChangeEvent)}
}

func (b *failingSearchBackend) Unwatch(stream.SubscriberID) { b.unwatched = true }

func (b *failingSearchBackend) GetEntry(string) (*storage.Entry, error) {
	return nil, errors.New("not used")
}

func (b *failingSearchBackend) SearchByDN(string, storage.Scope) storage.Iterator {
	return failingIterator{}
}

// RFC 4511 section 4.5.2: a search ends with a SearchResultDone. Without it the
// client waits forever.
func TestPersistentSearchReportsStorageError(t *testing.T) {
	netConn := newMockConn()
	conn := NewConnection(netConn, nil)
	backend := &failingSearchBackend{}

	NewPersistentSearchHandler(backend).Handle(conn,
		&ldap.SearchRequest{BaseObject: "dc=example,dc=com", Scope: ldap.ScopeWholeSubtree},
		&PersistentSearchControl{ChangeTypes: ChangeTypeAdd}, 7)

	msg, err := ldap.ParseLDAPMessage(netConn.writeBuf.Bytes())
	if err != nil {
		t.Fatalf("no valid response: %v", err)
	}
	if msg.MessageID != 7 {
		t.Errorf("message ID = %d, want 7", msg.MessageID)
	}
	if msg.Operation.Tag != ldap.ApplicationSearchResultDone {
		t.Fatalf("operation tag = %d, want SearchResultDone", msg.Operation.Tag)
	}
	code, err := ber.NewBERDecoder(msg.Operation.Data).ReadEnumerated()
	if err != nil {
		t.Fatalf("read result code: %v", err)
	}
	if code != int64(ldap.ResultOperationsError) {
		t.Errorf("result code = %d, want operationsError", code)
	}
	if !backend.unwatched {
		t.Error("the subscription is still active")
	}
}
