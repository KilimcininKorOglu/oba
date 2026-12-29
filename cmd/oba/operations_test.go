package main

import (
	"bytes"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"testing"
	"time"

	"github.com/KilimcininKorOglu/oba/internal/config"
	"github.com/KilimcininKorOglu/oba/internal/ldap"
	"github.com/KilimcininKorOglu/oba/internal/server"
	"github.com/KilimcininKorOglu/oba/internal/testutil"
	"github.com/KilimcininKorOglu/oba/internal/testutil/bertest"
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

// The result codes of RFC 3909, 2.3.
const (
	canceled        ldap.ResultCode = 118
	noSuchOperation ldap.ResultCode = 119

	cancelOID = "1.3.6.1.1.8"
)

func (c *ldapClient) sendCancel(id int) {
	c.t.Helper()
	e := bertest.NewEncoder(16)
	pos := e.BeginSequence()
	e.WriteInteger(int64(id))
	e.EndSequence(pos)
	c.sendExtended(cancelOID, e.Bytes())
}

// receiveCanceled reads the end of a canceled search and the answer to the cancel
// request, which can come in any order.
func (c *ldapClient) receiveCanceled(id int) {
	c.t.Helper()
	ends := map[int]*ldap.LDAPMessage{}
	for entries := 0; len(ends) < 2; {
		message := c.receive()
		if message.Operation.Tag == ldap.ApplicationSearchResultEntry {
			if entries++; entries > 1 {
				c.t.Fatal("the search goes on after the cancel request")
			}
			continue
		}
		ends[message.MessageID] = message
	}
	if ends[id] == nil || ends[c.nextID] == nil {
		c.t.Fatalf("answers to %v, want %d and %d", ends, id, c.nextID)
	}
	testutil.Equal(c.t, "operation", ends[id].Operation.Tag, ldap.ApplicationSearchResultDone)
	testutil.Equal(c.t, "result of the search", resultCode(c.t, ends[id]), canceled)
	testutil.Equal(c.t, "result of the cancel", parseExtended(c.t, ends[c.nextID]).code, ldap.ResultSuccess)
}

// RFC 3909, 3: the canceled operation fails with canceled, and the cancel request
// succeeds.
func TestCancelStopsASearch(t *testing.T) {
	log := filepath.Join(t.TempDir(), "server.log")
	c := connectAs(t, newDirectoryServer(t, nil, func(cfg *config.Config) {
		cfg.Logging.Level, cfg.Logging.Output = "debug", log
	}), rootDN, rootPW)
	search := c.startSearch()
	c.sendCancel(search)
	// The search can send results until the server has handled the request.
	waitFor(t, "the server handles the cancel request", func() bool {
		return bytes.Contains(testutil.Must(os.ReadFile(log))(t), []byte(`"cancel request"`))
	})
	c.receiveCanceled(search)
	c.sendCancel(search)
	testutil.Equal(t, "second cancel", c.receiveExtended().code, noSuchOperation)

	c.send(ldap.ApplicationSearchRequest, searchOptions{equal: [2]string{"uid", "bob"}}.encode(), persistentSearch())
	search = c.nextID
	testutil.Equal(t, "persistent search", c.receiveChanges(1)[0].dn, bobDN)
	c.sendCancel(search)
	c.receiveCanceled(search)
}

func TestCancelWithoutAnOperation(t *testing.T) {
	c := connect(t, newDirectoryServer(t, nil))
	c.sendCancel(77)
	testutil.Equal(t, "unknown ID", c.receiveExtended().code, noSuchOperation)
	for name, value := range map[string][]byte{
		"no value": nil, "empty": {}, "no sequence": {0x02, 0x01, 0x01}, "no ID": {0x30, 0x00},
		"more than the ID": {0x30, 0x06, 0x02, 0x01, 0x01, 0x02, 0x01, 0x01}, "data behind": {0x30, 0x03, 0x02, 0x01, 0x01, 0x05, 0x00},
	} {
		testutil.Equal(t, name, c.extended(cancelOID, value).code, ldap.ResultProtocolError)
	}
	entries, code := c.search(searchOptions{rootDSE: true, attributes: []string{"+"}})
	testutil.Equal(t, "root DSE", code, ldap.ResultSuccess)
	if oids := entries[""].attributes["supportedExtension"]; !slices.Contains(oids, cancelOID) {
		t.Errorf("supportedExtension = %v, want also %s", oids, cancelOID)
	}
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
	loginID := c.nextID
	// The search can send results until the server has handled the login. The server
	// takes the next request only after that.
	c.sendExtended(whoAmI, nil)

	user := c.expectStopped(search)
	testutil.Equal(t, "waiting request", user.MessageID, waiting)
	testutil.Equal(t, "its user", string(parseExtended(t, user).value), "dn:"+aliceDN)
	login := c.receive()
	testutil.Equal(t, "message ID of the login", login.MessageID, loginID)
	testutil.Equal(t, "login", resultCode(t, login), ldap.ResultSuccess)
	testutil.Equal(t, "persistent searches", srv.persistentSearchHandler.ActiveSessions(), 0)
	testutil.Equal(t, "new user", string(c.receiveExtended().value), "dn:"+rootDN)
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
