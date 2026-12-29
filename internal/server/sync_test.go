package server

import (
	"bytes"
	"context"
	"testing"

	"github.com/KilimcininKorOglu/oba/internal/ber"
	"github.com/KilimcininKorOglu/oba/internal/ldap"
	"github.com/KilimcininKorOglu/oba/internal/testutil"
)

// changingContent always has a change to read. It calls onRead during the read with
// this number, so that a right can end at the worst time.
type changingContent struct {
	reads  int
	number int
	onRead func()
	result *OperationResult // Of the read with the number
}

func (c *changingContent) Open(*ldap.SearchRequest, *SyncControl) SyncContent { return c }

func (c *changingContent) Changed() <-chan struct{} {
	changed := make(chan struct{})
	close(changed)
	return changed
}

func (c *changingContent) Next(context.Context) (*SyncChanges, *OperationResult) {
	c.reads++
	if c.reads < c.number {
		return &SyncChanges{Cookie: []byte("first")}, nil
	}
	c.onRead()
	if c.result != nil {
		return nil, c.result
	}
	secret := &SearchEntry{DN: "uid=carol,dc=example,dc=com"}
	return &SyncChanges{Changed: []SyncEntry{{Entry: secret}}, Cookie: []byte("second")}, nil
}

// docs/ldap-design.md: the open search checks the account and the right to work in the
// name of another user before each answer. A right that ends during the read gives the
// refusal, and the client gets nothing of what the server read.
func TestSynchronizationChecksRightsAfterTheRead(t *testing.T) {
	refresh := &OperationResult{ResultCode: ldap.ResultSyncRefreshRequired}
	for name, tt := range map[string]struct {
		content       changingContent
		closedAccount bool
	}{
		"right during the first read":    {content: changingContent{number: 1}},
		"right during a later read":      {content: changingContent{number: 2}},
		"right, and the read is refused": {content: changingContent{number: 2, result: refresh}},
		"account during a later read":    {content: changingContent{number: 2}, closedAccount: true},
	} {
		t.Run(name, func(t *testing.T) {
			var ended bool
			denied := func(code ldap.ResultCode) *OperationResult {
				if !ended {
					return nil
				}
				return &OperationResult{ResultCode: code}
			}
			handler := NewHandler()
			identity := "dn:uid=alice,dc=example,dc=com"
			handler.SetProxyCheck(func(_, identity string) (string, *OperationResult) {
				return identity, denied(ldap.ResultAuthorizationDenied)
			})
			if tt.closedAccount {
				handler.SetUserCheck(func(string) *OperationResult { return denied(ldap.ResultUnwillingToPerform) })
			}
			tt.content.onRead = func() { ended = true }

			netConn := newMockConn()
			conn := NewConnection(netConn, &Server{Handler: handler})
			conn.setUser("uid=bob,dc=example,dc=com", true)
			conn.SetSyncBackend(&tt.content)
			(&syncSearch{
				conn:    conn,
				msg:     newRequest(createSearchRequest(7, "dc=example,dc=com", ldap.ScopeWholeSubtree)),
				req:     &ldap.SearchRequest{BaseObject: "dc=example,dc=com", Options: ldap.Options{Proxy: &identity}},
				control: &SyncControl{Persist: true},
			}).run()

			testutil.Equal(t, "reads", tt.content.reads, tt.content.number)
			testutil.Equal(t, "the client has the entry", bytes.Contains(netConn.getWrittenData(), []byte("carol")), false)
			last := lastMessage(t, netConn.getWrittenData())
			if tt.closedAccount {
				testutil.Equal(t, "message ID of the notice", last.MessageID, 0)
				return
			}
			testutil.Equal(t, "last message", last.Operation.Tag, ldap.ApplicationSearchResultDone)
			code := testutil.Must(ber.NewBERDecoder(last.Operation.Data).ReadEnumerated())(t)
			testutil.Equal(t, "result", ldap.ResultCode(code), ldap.ResultAuthorizationDenied)
		})
	}
}

// lastMessage returns the last of the messages.
func lastMessage(t *testing.T, data []byte) *ldap.LDAPMessage {
	t.Helper()
	var last *ldap.LDAPMessage
	for decoder := ber.NewBERDecoder(data); decoder.Remaining() > 0; {
		start := len(data) - decoder.Remaining()
		testutil.Must(decoder.ReadSequenceContents())(t)
		last = testutil.Must(ldap.ParseLDAPMessage(data[start : len(data)-decoder.Remaining()]))(t)
	}
	if last == nil {
		t.Fatal("the server sent nothing")
	}
	return last
}
