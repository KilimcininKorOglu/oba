package main

import (
	"net"
	"testing"
	"time"

	"github.com/KilimcininKorOglu/oba/internal/ldap"
	"github.com/KilimcininKorOglu/oba/internal/testutil"
)

// docs/ldap-design.md: clients without a running change do not delay the stop, and
// they learn the reason (RFC 4511, 4.4.1: unavailable).
func TestStopDoesNotWaitForClients(t *testing.T) {
	l := startLiveServer(t)
	idle := dialLDAP(t, l.config.Server.Address)
	testutil.Equal(t, "LDAP connection", idle.works(), ldap.ResultSuccess)
	idleTLS := dialLDAPS(t, l.tlsAddress)
	testutil.Equal(t, "LDAPS connection", idleTLS.works(), ldap.ResultSuccess)

	watcher := dialLDAP(t, l.config.Server.Address)
	testutil.Equal(t, "login", watcher.bind(rootDN, rootPW), ldap.ResultSuccess)
	watcher.send(ldap.ApplicationSearchRequest, searchOptions{}.encode(), persistentSearch())
	waitFor(t, "the persistent search runs", func() bool { return l.persistentSearchHandler.ActiveSessions() == 1 })

	// This client never begins its TLS handshake.
	silent := testutil.Must(net.Dial("tcp", l.tlsAddress))(t)
	defer testutil.Close(t, silent)
	waitFor(t, "all connections are open", func() bool { return l.connections.Load() == 4 })

	start := time.Now()
	l.stop()
	if took := time.Since(start); took > 5*time.Second {
		t.Errorf("the stop took %v", took)
	}
	idle.receiveNotice(ldap.ResultUnavailable)
	idleTLS.receiveNotice(ldap.ResultUnavailable)
	for message := watcher.receive(); ; message = watcher.receive() {
		if message.MessageID == 0 {
			testutil.Equal(t, "notice to the persistent search", resultCode(t, message), ldap.ResultUnavailable)
			break
		}
	}
	watcher.expectClosed()
	l.start() // The cleanup stops it.
}
