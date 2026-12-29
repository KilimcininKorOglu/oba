package main

import (
	"crypto/tls"
	"errors"
	"io"
	"net"
	"os"
	"testing"
	"time"

	"github.com/KilimcininKorOglu/oba/internal/ldap"
	"github.com/KilimcininKorOglu/oba/internal/server"
	"github.com/KilimcininKorOglu/oba/internal/testutil"
)

const shortTimeout = 200 * time.Millisecond

func dialLDAP(t *testing.T, address string) *ldapClient {
	t.Helper()
	conn := testutil.Must(net.Dial("tcp", address))(t)
	t.Cleanup(func() { testutil.Close(t, conn) })
	return &ldapClient{t: t, conn: conn}
}

func dialLDAPS(t *testing.T, address string) *ldapClient {
	t.Helper()
	conn := testutil.Must(tls.Dial("tcp", address, &tls.Config{InsecureSkipVerify: true}))(t) // #nosec G402 -- test certificate
	t.Cleanup(func() { testutil.Close(t, conn) })
	return &ldapClient{t: t, conn: conn}
}

func (c *ldapClient) works() ldap.ResultCode {
	c.t.Helper()
	return c.extended(whoAmI, nil).code
}

// receiveNotice checks that the server ends the connection with a Notice of
// Disconnection (RFC 4511, 4.4.1).
func (c *ldapClient) receiveNotice(code ldap.ResultCode) {
	c.t.Helper()
	testutil.NoError(c.t, c.conn.SetDeadline(time.Now().Add(10*time.Second)))
	notice := c.receive()
	testutil.Equal(c.t, "operation", notice.Operation.Tag, ldap.ApplicationExtendedResponse)
	testutil.Equal(c.t, "message ID", notice.MessageID, 0)
	testutil.Equal(c.t, "result", resultCode(c.t, notice), code)
	c.expectClosed()
}

// expectClosed checks that the server closes the connection and sends no more.
func (c *ldapClient) expectClosed() {
	c.t.Helper()
	// A pipe that the server has closed already takes no deadline.
	if err := c.conn.SetDeadline(time.Now().Add(10 * time.Second)); !errors.Is(err, io.ErrClosedPipe) {
		testutil.NoError(c.t, err)
	}
	rest, err := io.ReadAll(c.conn)
	if errors.Is(err, os.ErrDeadlineExceeded) {
		c.t.Fatal("the connection stays open")
	}
	testutil.Equal(c.t, "bytes before the end", len(rest), 0)
}

// docs/ldap-design.md: maxConnections counts LDAP and LDAPS connections together.
func TestConnectionLimit(t *testing.T) {
	l := startLiveServer(t)
	address := l.config.Server.Address
	l.SetMaxConnections(2)

	first := dialLDAP(t, address)
	testutil.Equal(t, "first connection", first.works(), ldap.ResultSuccess)
	second := dialLDAPS(t, l.tlsAddress)
	testutil.Equal(t, "second connection", second.works(), ldap.ResultSuccess)

	dialLDAP(t, address).receiveNotice(ldap.ResultBusy)
	conn, err := tls.Dial("tcp", l.tlsAddress, &tls.Config{InsecureSkipVerify: true}) // #nosec G402 -- test certificate
	if err == nil {
		testutil.Close(t, conn)
		t.Error("LDAPS accepts a connection above the limit")
	}
	testutil.Equal(t, "first connection after the limit", first.works(), ldap.ResultSuccess)
	testutil.Equal(t, "second connection after the limit", second.works(), ldap.ResultSuccess)

	// A lower limit closes no open connection, and 0 means no limit.
	l.SetMaxConnections(1)
	testutil.Equal(t, "first connection with a lower limit", first.works(), ldap.ResultSuccess)
	l.SetMaxConnections(0)
	testutil.Equal(t, "connection without a limit", dialLDAP(t, address).works(), ldap.ResultSuccess)
}

func TestClosedConnectionMakesRoom(t *testing.T) {
	l := startLiveServer(t)
	l.SetMaxConnections(1)
	first := dialLDAP(t, l.config.Server.Address)
	testutil.Equal(t, "first connection", first.works(), ldap.ResultSuccess)
	first.send(ldap.ApplicationUnbindRequest, nil)
	first.expectClosed()

	// The server counts the connection until its goroutine has ended.
	waitFor(t, "a new connection works", func() bool {
		c := dialLDAP(t, l.config.Server.Address)
		c.sendExtended(whoAmI, nil)
		return c.receive().MessageID == c.nextID
	})
}

// docs/ldap-design.md: a message must arrive within readTimeout from its first
// byte, and a connection without a request stays open.
func TestReadTimeout(t *testing.T) {
	srv := newDirectoryServer(t, exampleRules(), withCertificate(t))
	srv.SetReadTimeout(shortTimeout)

	idle := connect(t, srv)
	search := connectAs(t, srv, aliceDN, userSecret)
	search.send(ldap.ApplicationSearchRequest, searchOptions{equal: [2]string{"uid", "bob"}}.encode(),
		ldap.Control{OID: server.PersistentSearchOID, Criticality: true})
	testutil.Equal(t, "entry of the persistent search", search.receiveChanges(1)[0].dn, bobDN)

	half := connect(t, srv)
	testutil.NoError(t, half.conn.SetDeadline(time.Now().Add(10*time.Second)))
	testutil.Must(half.conn.Write([]byte{0x30, 0x0C, 0x02}))(t)
	half.expectClosed()

	time.Sleep(2 * shortTimeout)
	testutil.Equal(t, "idle connection", idle.works(), ldap.ResultSuccess)
	root := connectAs(t, srv, rootDN, rootPW)
	testutil.Equal(t, "modify", root.replace(bobDN, "mail", "new@example.com"), ldap.ResultSuccess)
	testutil.Equal(t, "change for the persistent search", search.receiveChanges(1)[0].dn, bobDN)
}

func TestReadTimeoutOfHandshakes(t *testing.T) {
	l := startLiveServer(t)
	l.SetReadTimeout(shortTimeout)
	dialLDAP(t, l.tlsAddress).expectClosed() // It says nothing on the LDAPS port.

	c := dialLDAP(t, l.config.Server.Address)
	testutil.Equal(t, "StartTLS", c.extended(startTLS, nil).code, ldap.ResultSuccess)
	c.expectClosed()
}

// A client that does not read its answers must not hold the server.
func TestWriteTimeout(t *testing.T) {
	srv := newDirectoryServer(t, nil)
	srv.SetWriteTimeout(shortTimeout)
	clientSide, serverSide := net.Pipe()
	ended := make(chan struct{})
	go func() {
		defer close(ended)
		srv.handleConnection(serverSide, false)
	}()
	c := &ldapClient{t: t, conn: clientSide}
	c.sendExtended(whoAmI, nil)
	select {
	case <-ended:
	case <-time.After(10 * time.Second):
		t.Error("the server waits for a client that does not read")
	}
	testutil.Close(t, clientSide)
	<-ended
}
