package main

import (
	"errors"
	"os"
	"testing"
	"time"

	"github.com/KilimcininKorOglu/oba/internal/ldap"
	"github.com/KilimcininKorOglu/oba/internal/server"
	"github.com/KilimcininKorOglu/oba/internal/testutil"
)

// Tests of the operations of one connection. The rules are in docs/ldap-design.md,
// "Operations". The client side of net.Pipe takes a message only when it reads, so
// a search runs until its results are read.

// startSearch starts a search for the five entries of the directory and reads the
// first result. The server then waits with the second one. It returns the message
// ID.
func (c *ldapClient) startSearch() int {
	c.t.Helper()
	c.send(ldap.ApplicationSearchRequest, searchOptions{}.encode())
	parseEntry(c.t, c.receive())
	return c.nextID
}

func (c *ldapClient) abandon(id int, controls ...ldap.Control) {
	c.t.Helper()
	c.send(ldap.ApplicationAbandonRequest, testutil.Must((&ldap.AbandonRequest{MessageID: id}).Encode())(c.t), controls...)
}

func (c *ldapClient) sendReplace(dn, attribute, value string) {
	c.t.Helper()
	c.send(ldap.ApplicationModifyRequest, testutil.Must((&ldap.ModifyRequest{Object: dn, Changes: []ldap.Modification{{
		Operation: ldap.ModifyOperationReplace,
		Attribute: ldap.Attribute{Type: attribute, Values: [][]byte{[]byte(value)}},
	}}}).Encode())(c.t))
}

func (c *ldapClient) sendBind(dn, password string) {
	c.t.Helper()
	c.send(ldap.ApplicationBindRequest, testutil.Must((&ldap.BindRequest{
		Version: 3, Name: dn, AuthMethod: ldap.AuthMethodSimple, SimplePassword: []byte(password),
	}).Encode())(c.t))
}

// receiveRest reads the messages of the operation id up to the first message of
// another operation and returns both.
func (c *ldapClient) receiveRest(id int) (rest []*ldap.LDAPMessage, next *ldap.LDAPMessage) {
	c.t.Helper()
	for {
		message := c.receive()
		if message.MessageID != id {
			return rest, message
		}
		rest = append(rest, message)
	}
}

// expectStopped checks that a stopped search sends at most the result that was on
// its way, and returns the next message.
func (c *ldapClient) expectStopped(id int) *ldap.LDAPMessage {
	c.t.Helper()
	rest, next := c.receiveRest(id)
	if len(rest) > 1 {
		c.t.Errorf("%d messages after the end of the search, want at most 1", len(rest))
	}
	for _, message := range rest {
		testutil.Equal(c.t, "operation", message.Operation.Tag, ldap.ApplicationSearchResultEntry)
	}
	return next
}

func persistentSearch() ldap.Control {
	return ldap.Control{OID: server.PersistentSearchOID, Criticality: true}
}

func mailOf(t *testing.T, srv *LDAPServer, dn string) string {
	t.Helper()
	entry := testutil.Must(srv.backend.As(rootDN).Get(dn))(t)
	return entry.GetFirstAttribute("mail")
}

// RFC 4511, 4.11: the server must stop a search that is abandoned and must not
// send its SearchResultDone.
func TestAbandonStopsASearch(t *testing.T) {
	c := connectAs(t, newDirectoryServer(t, nil), rootDN, rootPW)
	search := c.startSearch()
	c.abandon(search)
	c.sendExtended(whoAmI, nil)
	testutil.Equal(t, "next answer", c.expectStopped(search).MessageID, c.nextID)
	testutil.Equal(t, "the connection works", c.works(), ldap.ResultSuccess)
}

func TestAbandonStopsAPersistentSearch(t *testing.T) {
	srv := newDirectoryServer(t, exampleRules())
	root := connectAs(t, srv, rootDN, rootPW)
	c := connectAs(t, srv, aliceDN, userSecret)
	c.send(ldap.ApplicationSearchRequest, searchOptions{equal: [2]string{"uid", "bob"}}.encode(), persistentSearch())
	testutil.Equal(t, "first result", c.receiveChanges(1)[0].dn, bobDN)
	c.abandon(c.nextID)
	waitFor(t, "the search ends", func() bool { return srv.persistentSearchHandler.ActiveSessions() == 0 })
	testutil.Equal(t, "change", root.replace(bobDN, "mail", "new@example.com"), ldap.ResultSuccess)
	testutil.Equal(t, "next answer", c.works(), ldap.ResultSuccess)
}

// A request that has not started is never performed after its abandon.
func TestAbandonDropsAWaitingRequest(t *testing.T) {
	srv := newDirectoryServer(t, nil)
	c := connectAs(t, srv, rootDN, rootPW)
	before := mailOf(t, srv, bobDN)
	search := c.startSearch()
	c.sendReplace(bobDN, "mail", "new@example.com")
	c.abandon(c.nextID)
	c.sendExtended(whoAmI, nil)
	rest, next := c.receiveRest(search)
	testutil.Equal(t, "messages of the search", len(rest), 5) // 4 entries and the end
	testutil.Equal(t, "next answer", next.MessageID, c.nextID)
	testutil.Equal(t, "mail", mailOf(t, srv, bobDN), before)
}

// RFC 4511, 4.1.11: an abandon request with an unknown critical control has no
// effect.
func TestAbandonWithAnUnknownCriticalControl(t *testing.T) {
	c := connectAs(t, newDirectoryServer(t, nil), rootDN, rootPW)
	search := c.startSearch()
	c.abandon(search, ldap.Control{OID: unknownControl, Criticality: true})
	c.sendExtended(whoAmI, nil)
	rest, next := c.receiveRest(search)
	testutil.Equal(t, "messages of the search", len(rest), 5)
	testutil.Equal(t, "next answer", next.MessageID, c.nextID)
}

// A new login stops the running search. A request that came before it still has
// the rights of the old user.
func TestBindStopsTheSearches(t *testing.T) {
	srv := newDirectoryServer(t, exampleRules())
	c := connectAs(t, srv, aliceDN, userSecret)
	c.send(ldap.ApplicationSearchRequest, searchOptions{equal: [2]string{"uid", "bob"}}.encode(), persistentSearch())
	testutil.Equal(t, "persistent search", c.receiveChanges(1)[0].dn, bobDN)
	waitFor(t, "the persistent search runs", func() bool { return srv.persistentSearchHandler.ActiveSessions() == 1 })
	search := c.startSearch()
	c.sendExtended(whoAmI, nil)
	waiting := c.nextID
	c.sendBind(rootDN, rootPW)

	user := c.expectStopped(search)
	testutil.Equal(t, "waiting request", user.MessageID, waiting)
	testutil.Equal(t, "its user", string(parseExtended(t, user).value), "dn:"+aliceDN)
	login := c.receive()
	testutil.Equal(t, "message ID of the login", login.MessageID, c.nextID)
	testutil.Equal(t, "login", resultCode(t, login), ldap.ResultSuccess)
	testutil.Equal(t, "persistent searches", srv.persistentSearchHandler.ActiveSessions(), 0)
	testutil.Equal(t, "new user", string(c.extended(whoAmI, nil).value), "dn:"+rootDN)
	testutil.Equal(t, "change", c.replace(bobDN, "mail", "new@example.com"), ldap.ResultSuccess)
}

// When the client leaves, its search stops and its waiting changes are made with
// the rights that each one has.
func TestLeavingClient(t *testing.T) {
	for name, leave := range map[string]func(c *ldapClient){
		"unbind": func(c *ldapClient) { c.send(ldap.ApplicationUnbindRequest, nil) },
		"close":  func(c *ldapClient) { testutil.Close(c.t, c.conn) },
	} {
		t.Run(name, func(t *testing.T) {
			srv := newDirectoryServer(t, exampleRules())
			before := mailOf(t, srv, aliceDN)
			c := connectAs(t, srv, rootDN, rootPW)
			c.startSearch()
			c.sendReplace(bobDN, "mail", "new@example.com")
			c.sendBind(bobDN, userSecret)
			c.sendReplace(aliceDN, "mail", "new@example.com") // bob may not
			leave(c)
			waitFor(t, "the change of the root user", func() bool { return mailOf(t, srv, bobDN) == "new@example.com" })
			testutil.Equal(t, "mail of alice", mailOf(t, srv, aliceDN), before)
		})
	}
}

// A client that sends without reading must not fill the memory of the server.
func TestWaitingRequestsAreLimited(t *testing.T) {
	const limit = 64
	c := connectAs(t, newDirectoryServer(t, nil), rootDN, rootPW)
	search := c.startSearch()
	for range limit + 1 { // The reader holds one more while it waits.
		c.sendExtended(whoAmI, nil)
	}
	testutil.NoError(t, c.conn.SetDeadline(time.Now().Add(shortTimeout)))
	if n, err := c.conn.Write([]byte{0x30}); n != 0 || !errors.Is(err, os.ErrDeadlineExceeded) {
		t.Fatalf("the server took %d bytes above the limit, error %v", n, err)
	}
	testutil.NoError(t, c.conn.SetDeadline(time.Now().Add(10*time.Second)))
	rest, next := c.receiveRest(search)
	testutil.Equal(t, "messages of the search", len(rest), 5)
	for id := search + 1; id < search+limit+1; id++ {
		testutil.Equal(t, "message ID", next.MessageID, id)
		next = c.receive()
	}
	testutil.Equal(t, "last message ID", next.MessageID, c.nextID)
}
