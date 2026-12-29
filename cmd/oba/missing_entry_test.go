package main

import (
	"reflect"
	"slices"
	"testing"

	"github.com/KilimcininKorOglu/oba/internal/ldap"
	"github.com/KilimcininKorOglu/oba/internal/testutil"
)

const missingDN = "cn=x, OU=None, ou=Users,dc=example,dc=com"

// RFC 4511, 4.1.9: the matchedDN of noSuchObject is the name of the nearest
// entry above. docs/ldap-design.md: a DN is shown as the entry has it.
func TestMissingEntryNamesTheNearestOne(t *testing.T) {
	srv := newDirectoryServer(t, exampleRules())
	root := connectAs(t, srv, rootDN, rootPW)
	value := []ldap.Attribute{{Type: "objectClass", Values: [][]byte{[]byte("device")}}}
	before := len(entriesOf(t, srv))
	for name, tt := range map[string]struct {
		tag  int
		op   encodable
		want string
	}{
		"delete": {ldap.ApplicationDelRequest, &ldap.DeleteRequest{DN: missingDN}, usersDN},
		"add":    {ldap.ApplicationAddRequest, &ldap.AddRequest{Entry: missingDN, Attributes: value}, usersDN},
		"modify": {ldap.ApplicationModifyRequest, &ldap.ModifyRequest{Object: missingDN, Changes: []ldap.Modification{{
			Operation: ldap.ModifyOperationReplace, Attribute: ldap.Attribute{Type: "cn"},
		}}}, usersDN},
		"search":         {ldap.ApplicationSearchRequest, searchOptions{base: missingDN}, usersDN},
		"no entry above": {ldap.ApplicationSearchRequest, searchOptions{base: "cn=x,dc=other"}, ""},
		"direct child":   {ldap.ApplicationSearchRequest, searchOptions{base: "cn=x,dc=example,dc=com"}, "dc=example,dc=com"},
	} {
		t.Run(name, func(t *testing.T) {
			root.t = t
			code, matched := root.requestResult(tt.tag, tt.op)
			testutil.Equal(t, "result", code, ldap.ResultNoSuchObject)
			testutil.Equal(t, "matchedDN", matched, tt.want)
		})
	}
	testutil.Equal(t, "entries", len(entriesOf(t, srv)), before)
}

// The answer must not tell a user which of the hidden entries exist.
func TestSearchBaseHidesEntries(t *testing.T) {
	anonymous := connect(t, newDirectoryServer(t, exampleRules()))
	for _, base := range []string{"ou=groups,dc=example,dc=com", "ou=none,dc=example,dc=com"} {
		code, matched := anonymous.requestResult(ldap.ApplicationSearchRequest, searchOptions{base: base})
		testutil.Equal(t, "result for "+base, code, ldap.ResultNoSuchObject)
		testutil.Equal(t, "matchedDN for "+base, matched, "")
	}
	// The user may find entries below the hidden base, and none of them matches.
	code := anonymous.request(ldap.ApplicationSearchRequest, searchOptions{equal: [2]string{"uid", "nobody"}})
	testutil.Equal(t, "no match", code, ldap.ResultSuccess)
}

func TestSearchRefusesAnInvalidBase(t *testing.T) {
	root := connectAs(t, newDirectoryServer(t, exampleRules()), rootDN, rootPW)
	for _, base := range []string{"no name", "cn=d1,,dc=example,dc=com"} {
		testutil.Equal(t, "search below "+base, root.request(ldap.ApplicationSearchRequest, searchOptions{base: base}), ldap.ResultInvalidDNSyntax)
		root.send(ldap.ApplicationSearchRequest, searchOptions{base: base}.encode(), persistentSearch())
		testutil.Equal(t, "persistent search below "+base, resultCode(t, root.receive()), ldap.ResultInvalidDNSyntax)
	}
}

// RFC 4514: every spelling names the same entry, and the answer has the written one.
func TestEverySpellingOverLDAP(t *testing.T) {
	const written, other = `CN=Lab\, North,ou=users,dc=example,dc=com`, `2.5.4.3=lab\2C  north , OU=users,DC=example,dc=com`
	srv := newDirectoryServer(t, exampleRules())
	root := connectAs(t, srv, rootDN, rootPW)
	watcher := connectAs(t, srv, rootDN, rootPW)
	watcher.send(ldap.ApplicationSearchRequest, searchOptions{base: "OU=USERS, dc=example,dc=com", equal: [2]string{"objectClass", "device"}}.encode(), persistentSearch())
	waitFor(t, "the persistent search runs", func() bool { return srv.persistentSearchHandler.ActiveSessions() == 1 })

	attributes := map[string]string{"objectClass": "device"}
	testutil.Equal(t, "add", root.add(written, attributes), ldap.ResultSuccess)
	testutil.Equal(t, "change for the persistent search", watcher.receiveChanges(1)[0].dn, written)
	before := entriesOf(t, srv)
	testutil.Equal(t, "add again", root.add(other, attributes), ldap.ResultEntryAlreadyExists)
	testutil.Equal(t, "add with an empty level", root.add("cn=d1,,"+usersDN, attributes), ldap.ResultInvalidDNSyntax)
	if after := entriesOf(t, srv); !reflect.DeepEqual(after, before) {
		t.Errorf("a refused add changed the directory: %v, want %v", after, before)
	}
	entries, code := root.search(searchOptions{base: other, baseOnly: true, equal: [2]string{"entryDN", other}, attributes: []string{"cn", "entryDN"}})
	testutil.Equal(t, "search", code, ldap.ResultSuccess)
	if got := entries[written].attributes; !slices.Equal(got["entryDN"], []string{written}) || !slices.Equal(got["cn"], []string{"Lab, North"}) {
		t.Errorf("entries = %v, want %s", entries, written)
	}
	testutil.Equal(t, "delete", root.request(ldap.ApplicationDelRequest, &ldap.DeleteRequest{DN: other}), ldap.ResultSuccess)
	testutil.Equal(t, "login in another spelling", connect(t, srv).bind(`userid=\61lice,ou=users,dc=example,dc=com`, userSecret), ldap.ResultSuccess)
}

// Every server must give an entry the same name, also after a restart.
func TestClusterKeepsWrittenNames(t *testing.T) {
	const unit, below = `OU=R\26D\, Ankara,dc=example,dc=com`, `cn=Rack\2B1,ou=r&d\2c ankara,dc=example,dc=com`
	c := newServerCluster(t, 3)
	c.start(1, 2, 3)
	leader := c.leader()
	root := c.root(leader%3 + 1)
	testutil.Equal(t, "add the unit", root.add(unit, map[string]string{"objectClass": "organizationalUnit"}), ldap.ResultSuccess)
	testutil.Equal(t, "add below", root.add(below, map[string]string{"objectClass": "device"}), ldap.ResultSuccess)
	c.checkEqual()
	c.stop(leader)
	c.start(leader)
	c.checkEqual()
	testutil.Equal(t, "move", c.root(leader).request(ldap.ApplicationModifyDNRequest,
		&ldap.ModifyDNRequest{Entry: `ou=R&D\2c Ankara,dc=example,dc=com`, NewRDN: "ou=Lab", DeleteOldRDN: true}), ldap.ResultSuccess)
	c.checkEqual()
	if _, found := entriesOf(t, c.servers[leader].LDAPServer)[`cn=Rack\2B1,ou=Lab,dc=example,dc=com`]; !found {
		t.Error("the entry below did not move with its written name")
	}
}
