package server

import (
	"context"
	"io"
	"net"
	"testing"
	"time"

	"github.com/KilimcininKorOglu/oba/internal/ber"
	"github.com/KilimcininKorOglu/oba/internal/ldap"
	"github.com/KilimcininKorOglu/oba/internal/testutil"
)

// slowServer holds each add and search until the test lets it go on.
type slowServer struct {
	started  chan struct{}
	release  chan struct{} // lets an add go on
	searched chan error    // the reason for the end of a search
	added    chan struct{}
	ended    chan struct{} // Handle has returned.
	client   net.Conn
	stop     context.CancelFunc // stops the server
}

func startSlowServer(t *testing.T) *slowServer {
	t.Helper()
	s := &slowServer{
		started: make(chan struct{}, 1), release: make(chan struct{}), searched: make(chan error, 1),
		added: make(chan struct{}, 1), ended: make(chan struct{}),
	}
	handler := NewHandler()
	handler.SetAddHandler(func(*Connection, *ldap.AddRequest) *OperationResult {
		s.started <- struct{}{}
		<-s.release
		s.added <- struct{}{}
		return &OperationResult{ResultCode: ldap.ResultSuccess}
	})
	handler.SetSearchHandler(func(ctx context.Context, _ *Connection, _ *ldap.SearchRequest) *SearchResult {
		s.started <- struct{}{}
		<-ctx.Done()
		s.searched <- ctx.Err()
		return &SearchResult{ResultCode: ldap.ResultOther}
	})
	client, server := net.Pipe()
	s.client = client
	testutil.NoError(t, client.SetDeadline(time.Now().Add(10*time.Second)))
	stopping, stop := context.WithCancel(context.Background())
	t.Cleanup(stop)
	s.stop = stop
	go func() {
		defer close(s.ended)
		NewConnection(server, &Server{Handler: handler, Stopping: stopping}).Handle()
	}()
	t.Cleanup(func() { testutil.Close(t, client) })
	return s
}

func (s *slowServer) send(t *testing.T, message []byte) {
	t.Helper()
	testutil.Must(s.client.Write(message))(t)
}

func (s *slowServer) receive(t *testing.T) *ldap.LDAPMessage {
	t.Helper()
	return receiveMessage(t, s.client)
}

// fixedDeadline keeps the deadline of the test. A pipe also refuses a new one when
// the other end has closed.
type fixedDeadline struct{ net.Conn }

func (fixedDeadline) SetReadDeadline(time.Time) error { return nil }

func receiveMessage(t *testing.T, client net.Conn) *ldap.LDAPMessage {
	t.Helper()
	return testutil.Must(NewConnection(fixedDeadline{client}, nil).ReadMessage())(t)
}

func abandonMessage(t *testing.T, messageID, target int) []byte {
	t.Helper()
	data := testutil.Must((&ldap.AbandonRequest{MessageID: target}).Encode())(t)
	message := &ldap.LDAPMessage{MessageID: messageID, Operation: &ldap.RawOperation{Tag: ldap.ApplicationAbandonRequest, Data: data}}
	return testutil.Must(message.Encode())(t)
}

func cancelMessage(t *testing.T, messageID, target int) []byte {
	t.Helper()
	value := []byte{0x30, 0x03, 0x02, 0x01, byte(target)}
	data := append([]byte{0x80, 0x0b}, "1.3.6.1.1.8"...)
	data = append(append(data, 0x81, byte(len(value))), value...)
	message := &ldap.LDAPMessage{MessageID: messageID, Operation: &ldap.RawOperation{Tag: ldap.ApplicationExtendedRequest, Data: data}}
	return testutil.Must(message.Encode())(t)
}

// messageResult returns the result code of the response to a message.
func messageResult(t *testing.T, message *ldap.LDAPMessage, messageID int) ldap.ResultCode {
	t.Helper()
	testutil.Equal(t, "message ID", message.MessageID, messageID)
	return ldap.ResultCode(testutil.Must(ber.NewBERDecoder(message.Operation.Data).ReadEnumerated())(t))
}

func wait[T any](t *testing.T, what string, c <-chan T) T {
	t.Helper()
	select {
	case value := <-c:
		return value
	case <-time.After(10 * time.Second):
		t.Fatalf("timeout: %s", what)
		panic("unreachable")
	}
}

// The search stops while it still looks for entries, not only when it sends them.
func TestRunningSearchStops(t *testing.T) {
	for name, stop := range map[string]func(s *slowServer){
		"abandon": func(s *slowServer) { s.send(t, abandonMessage(t, 2, 1)) },
		"bind":    func(s *slowServer) { s.send(t, createBindRequestMessage(2, 3, "", "")) },
		"unbind":  func(s *slowServer) { s.send(t, createUnbindRequestMessage(2)) },
		"close":   func(s *slowServer) { testutil.NoError(t, s.client.Close()) },
	} {
		t.Run(name, func(t *testing.T) {
			s := startSlowServer(t)
			s.send(t, createSearchRequestMessage(1, "dc=example,dc=com"))
			wait(t, "the search runs", s.started)
			stop(s)
			testutil.Equal(t, "end of the search", wait(t, "the search stops", s.searched), context.Canceled)
			if name == "unbind" || name == "close" {
				wait(t, "the connection ends", s.ended)
				return
			}
			// The next answer belongs to the next request.
			s.send(t, createBindRequestMessage(3, 3, "", ""))
			want := map[string]int{"abandon": 3, "bind": 2}[name]
			testutil.Equal(t, "message ID", s.receive(t).MessageID, want)
		})
	}
}

// RFC 3909, 3: a request that waits can be canceled, but not a bind and not the
// cancel request itself.
func TestCancelOfAWaitingRequest(t *testing.T) {
	const canceled, cannotCancel ldap.ResultCode = 118, 121
	s := startSlowServer(t)
	s.send(t, createAddRequestMessage(1, "cn=first,dc=example,dc=com"))
	wait(t, "the first add runs", s.started)
	s.send(t, createAddRequestMessage(2, "cn=second,dc=example,dc=com"))
	s.send(t, createBindRequestMessage(3, 3, "", ""))
	for _, tt := range []struct {
		target int
		want   ldap.ResultCode
	}{{2, ldap.ResultSuccess}, {3, cannotCancel}, {4, cannotCancel}} {
		s.send(t, cancelMessage(t, 4, tt.target))
		testutil.Equal(t, "result of the cancel", messageResult(t, s.receive(t), 4), tt.want)
	}
	close(s.release)
	testutil.Equal(t, "first add", messageResult(t, s.receive(t), 1), ldap.ResultSuccess)
	testutil.Equal(t, "second add", messageResult(t, s.receive(t), 2), canceled)
	testutil.Equal(t, "bind", messageResult(t, s.receive(t), 3), ldap.ResultSuccess)
	testutil.Equal(t, "adds that started later", len(s.started), 0)
}

// RFC 4511, 4.1.1.1: a request must not have the message ID of one that is not
// finished. The ID of an abandoned request is free, because it gets no response.
func TestMessageIDInUse(t *testing.T) {
	s := startSlowServer(t)
	add := createAddRequestMessage
	s.send(t, add(1, "cn=first,dc=example,dc=com"))
	wait(t, "the first add runs", s.started)
	s.send(t, add(2, "cn=second,dc=example,dc=com"))
	s.send(t, abandonMessage(t, 3, 2))
	s.send(t, createBindRequestMessage(2, 3, "", ""))
	s.send(t, add(1, "cn=third,dc=example,dc=com"))
	testutil.Equal(t, "notice", messageResult(t, s.receive(t), 0), ldap.ResultProtocolError)
	if rest, err := io.ReadAll(s.client); err != nil || len(rest) != 0 {
		t.Errorf("after the notice the client reads %x, %v, want the end", rest, err)
	}
	close(s.release)
	wait(t, "the connection ends", s.ended)
	testutil.Equal(t, "adds that started later", len(s.started), 0)
}

// A change that runs is completed, whatever the client does.
func TestRunningChangeIsCompleted(t *testing.T) {
	t.Run("abandon", func(t *testing.T) {
		s := startSlowServer(t)
		s.send(t, createAddRequestMessage(1, "cn=test,dc=example,dc=com"))
		wait(t, "the add runs", s.started)
		s.send(t, abandonMessage(t, 2, 1))
		close(s.release)
		wait(t, "the add ends", s.added)
		answer := s.receive(t)
		testutil.Equal(t, "message ID", answer.MessageID, 1)
		testutil.Equal(t, "operation", answer.Operation.Tag, ldap.ApplicationAddResponse)
	})
	// RFC 3909, 3: tooLate has no effect on the operation.
	t.Run("cancel", func(t *testing.T) {
		s := startSlowServer(t)
		s.send(t, createAddRequestMessage(1, "cn=test,dc=example,dc=com"))
		wait(t, "the add runs", s.started)
		s.send(t, cancelMessage(t, 2, 1))
		testutil.Equal(t, "result of the cancel", messageResult(t, s.receive(t), 2), ldap.ResultCode(120))
		close(s.release)
		wait(t, "the add ends", s.added)
		testutil.Equal(t, "result of the add", messageResult(t, s.receive(t), 1), ldap.ResultSuccess)
	})
	t.Run("unbind", func(t *testing.T) {
		s := startSlowServer(t)
		s.send(t, createAddRequestMessage(1, "cn=test,dc=example,dc=com"))
		wait(t, "the add runs", s.started)
		s.send(t, createUnbindRequestMessage(2))
		if rest, err := io.ReadAll(s.client); err != nil || len(rest) != 0 {
			t.Errorf("after the unbind the client reads %x, %v, want the end", rest, err)
		}
		select {
		case <-s.ended:
			t.Error("the connection does not wait for the change")
		default:
		}
		close(s.release)
		wait(t, "the add ends", s.added)
		wait(t, "the connection ends", s.ended)
	})
}
