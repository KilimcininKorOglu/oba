package main

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"testing"

	"github.com/KilimcininKorOglu/oba/internal/ber"
	"github.com/KilimcininKorOglu/oba/internal/ldap"
	"github.com/KilimcininKorOglu/oba/internal/server"
	"github.com/KilimcininKorOglu/oba/internal/testutil"
)

// checkDisconnected reads the notice of disconnection and the end of the
// connection. RFC 4511, 4.4.1: message ID 0, the name 1.3.6.1.4.1.1466.20036.
func (c *ldapClient) checkDisconnected() {
	c.t.Helper()
	notice := c.receive()
	testutil.Equal(c.t, "message ID", notice.MessageID, 0)
	testutil.Equal(c.t, "operation", notice.Operation.Tag, ldap.ApplicationExtendedResponse)
	d := ber.NewBERDecoder(notice.Operation.Data)
	code := testutil.Must(d.ReadEnumerated())(c.t)
	testutil.Equal(c.t, "result", ldap.ResultCode(code), ldap.ResultStrongerAuthRequired)
	testutil.Must(d.ReadOctetString())(c.t)
	testutil.Must(d.ReadOctetString())(c.t)
	tag, _, name, err := d.ReadTaggedValue()
	testutil.NoError(c.t, err)
	testutil.Equal(c.t, "tag of the name", tag, 10)
	testutil.Equal(c.t, "name", string(name), "1.3.6.1.4.1.1466.20036")
	if _, err := c.conn.Read(make([]byte, 1)); !errors.Is(err, io.EOF) {
		c.t.Errorf("read after the notice = %v, want the end of the connection", err)
	}
}

// An administrator closes an account to keep its user out. A login from before
// must not work any longer.
func TestClosedAccountLosesItsConnection(t *testing.T) {
	for name, closeAccount := range map[string]func(root *ldapClient) ldap.ResultCode{
		"disabled": func(root *ldapClient) ldap.ResultCode { return root.replace(aliceDN, "obaDisabled", "TRUE") },
		"locked": func(root *ldapClient) ldap.ResultCode {
			return root.replace(aliceDN, "pwdAccountLockedTime", "20260101000000Z")
		},
		"deleted": func(root *ldapClient) ldap.ResultCode { return root.delete(aliceDN) },
	} {
		t.Run(name, func(t *testing.T) {
			srv := newDirectoryServer(t, exampleRules())
			root := connectAs(t, srv, rootDN, rootPW)
			writer := connectAs(t, srv, aliceDN, userSecret)
			watcher := connectAs(t, srv, aliceDN, userSecret)
			watcher.send(ldap.ApplicationSearchRequest, searchOptions{equal: [2]string{"uid", "bob"}}.encode(),
				ldap.Control{OID: server.PersistentSearchOID, Criticality: true})
			testutil.Equal(t, "first result", watcher.receiveChanges(1)[0].dn, bobDN)
			waitFor(t, "the persistent search runs", func() bool { return srv.persistentSearchHandler.ActiveSessions() == 1 })

			testutil.Equal(t, "close the account", closeAccount(root), ldap.ResultSuccess)
			before := entriesOf(t, srv)
			watcher.checkDisconnected()
			writer.send(ldap.ApplicationModifyRequest, testutil.Must((&ldap.ModifyRequest{
				Object: aliceDN, Changes: []ldap.Modification{{
					Operation: ldap.ModifyOperationReplace,
					Attribute: ldap.Attribute{Type: "mail", Values: [][]byte{[]byte("new@example.com")}},
				}},
			}).Encode())(t))
			writer.checkDisconnected()
			testutil.Equal(t, "entries", fmt.Sprint(entriesOf(t, srv)), fmt.Sprint(before))
		})
	}
}

// Everybody can lock an account with wrong passwords. That must not end the work
// of its user.
func TestFailedLoginsKeepTheConnection(t *testing.T) {
	srv := newDirectoryServer(t, exampleRules())
	srv.backend.SetRateLimitConfig(true, 1, 0)
	alice := connectAs(t, srv, aliceDN, userSecret)
	testutil.Equal(t, "wrong password", connect(t, srv).bind(aliceDN, "wrong"), ldap.ResultInvalidCredentials)
	testutil.Equal(t, "locked", srv.backend.IsAccountLocked(aliceDN), true)

	_, code := alice.search(searchOptions{})
	testutil.Equal(t, "search on the open connection", code, ldap.ResultSuccess)
}

// Every server must refuse the token, whichever server the administrator used.
func TestClosedAccountLosesItsTokenOnEachServer(t *testing.T) {
	c := newServerCluster(t, 3)
	c.start(1, 2, 3)
	c.checkEqual()
	testutil.Equal(t, "add alice", c.root(1).add(aliceDN, userAttributes("alice")), ldap.ResultSuccess)
	c.checkEqual()

	var login struct {
		Token string `json:"token"`
	}
	waitFor(t, "a login with a token", func() bool {
		resp, body := c.servers[1].send(http.MethodPost, "/auth/bind", fmt.Sprintf(`{"dn":%q,"password":%q}`, aliceDN, userSecret))
		return resp.StatusCode == http.StatusOK && json.Unmarshal([]byte(body), &login) == nil
	})
	status := func(id uint64) int {
		resp, _ := c.servers[id].send(http.MethodGet, "/entries/"+url.PathEscape(aliceDN), "", "Authorization", "Bearer "+login.Token)
		return resp.StatusCode
	}
	for id := range c.servers {
		waitFor(t, fmt.Sprintf("the token is valid on server %d", id), func() bool { return status(id) == http.StatusOK })
	}

	testutil.Equal(t, "disable on server 2", c.root(2).replace(aliceDN, "obaDisabled", "TRUE"), ldap.ResultSuccess)
	c.checkEqual()
	for id := range c.servers {
		testutil.Equal(t, fmt.Sprintf("status on server %d", id), status(id), http.StatusUnauthorized)
	}
}
