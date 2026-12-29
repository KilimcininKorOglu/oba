package server

import (
	"context"
	"testing"

	"github.com/KilimcininKorOglu/oba/internal/ber"
	"github.com/KilimcininKorOglu/oba/internal/ldap"
	"github.com/KilimcininKorOglu/oba/internal/storage"
	"github.com/KilimcininKorOglu/oba/internal/storage/stream"
)

// failingSearchBackend finds no entry and reports an error, as a damaged store
// does.
type failingSearchBackend struct {
	unwatched bool
}

func (b *failingSearchBackend) Watch(*Connection, *ldap.SearchRequest, []stream.OperationType) (*stream.Subscriber, *OperationResult) {
	return &stream.Subscriber{ID: 1, Channel: make(chan stream.ChangeEvent)}, nil
}

func (b *failingSearchBackend) Unwatch(stream.SubscriberID) { b.unwatched = true }

func (b *failingSearchBackend) Search(context.Context, *Connection, *ldap.SearchRequest) *SearchResult {
	return &SearchResult{ResultCode: ldap.ResultOperationsError, DiagnosticMessage: "page is damaged"}
}

func (b *failingSearchBackend) Show(*Connection, *ldap.SearchRequest, *storage.Entry) *SearchEntry {
	return nil
}

func (b *failingSearchBackend) CanFind(*Connection, *ldap.SearchRequest, string) bool { return false }

// RFC 4511 section 4.5.2: a search ends with a SearchResultDone. Without it the
// client waits forever.
func TestPersistentSearchReportsStorageError(t *testing.T) {
	netConn := newMockConn()
	conn := NewConnection(netConn, nil)
	backend := &failingSearchBackend{}

	NewPersistentSearchHandler(backend).Handle(conn,
		newRequest(createSearchRequest(7, "dc=example,dc=com", ldap.ScopeWholeSubtree)),
		&ldap.SearchRequest{BaseObject: "dc=example,dc=com", Scope: ldap.ScopeWholeSubtree},
		&PersistentSearchControl{ChangeTypes: ChangeTypeAdd})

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
