package server

import (
	"context"
	"net"
	"testing"
	"time"

	"github.com/KilimcininKorOglu/oba/internal/ldap"
	"github.com/KilimcininKorOglu/oba/internal/testutil"
)

// docs/ldap-design.md, "End of a Connection": a server that stops completes the
// change that runs, drops what waits and tells the client why it ends.
func TestStopCompletesARunningChange(t *testing.T) {
	s := startSlowServer(t)
	s.send(t, createAddRequestMessage(1, "cn=first,dc=example,dc=com"))
	wait(t, "the first add runs", s.started)
	s.send(t, createAddRequestMessage(2, "cn=second,dc=example,dc=com"))
	s.send(t, abandonMessage(t, 4, 99)) // The server reads it when the second add waits.
	s.stop()
	// A request that comes now must not cost the client the answer to the first.
	s.send(t, createAddRequestMessage(3, "cn=third,dc=example,dc=com"))
	select {
	case <-s.ended:
		t.Fatal("the connection does not wait for the change")
	case <-time.After(50 * time.Millisecond):
	}
	close(s.release)
	testutil.Equal(t, "first add", messageResult(t, s.receive(t), 1), ldap.ResultSuccess)
	testutil.Equal(t, "notice", messageResult(t, s.receive(t), 0), ldap.ResultUnavailable)
	wait(t, "the connection ends", s.ended)
	testutil.Equal(t, "adds that started later", len(s.started), 0)
}

func TestStopEndsASearch(t *testing.T) {
	s := startSlowServer(t)
	s.send(t, createSearchRequestMessage(1, "dc=example,dc=com"))
	wait(t, "the search runs", s.started)
	s.stop()
	testutil.Equal(t, "end of the search", wait(t, "the search stops", s.searched), context.Canceled)
	testutil.Equal(t, "notice", messageResult(t, s.receive(t), 0), ldap.ResultUnavailable)
	wait(t, "the connection ends", s.ended)
}

// A connection that is accepted while the server stops ends as well.
func TestStopBeforeTheConnection(t *testing.T) {
	stopping, stop := context.WithCancel(context.Background())
	stop()
	client, server := net.Pipe()
	defer testutil.Close(t, client)
	testutil.NoError(t, client.SetDeadline(time.Now().Add(10*time.Second)))
	ended := make(chan struct{})
	go func() {
		defer close(ended)
		NewConnection(server, &Server{Stopping: stopping}).Handle()
	}()
	testutil.Equal(t, "notice", messageResult(t, receiveMessage(t, client), 0), ldap.ResultUnavailable)
	wait(t, "the connection ends", ended)
}

// A client that takes no answer cannot hold up the stop.
func TestStopWithAClientThatDoesNotRead(t *testing.T) {
	s := startSlowServer(t)
	close(s.release)
	s.send(t, createAddRequestMessage(1, "cn=test,dc=example,dc=com"))
	wait(t, "the add ends", s.added)
	s.stop()
	wait(t, "the connection ends", s.ended)
}
