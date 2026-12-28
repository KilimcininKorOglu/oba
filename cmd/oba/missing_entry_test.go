package main

import (
	"testing"

	"github.com/KilimcininKorOglu/oba/internal/ldap"
	"github.com/KilimcininKorOglu/oba/internal/testutil"
)

const missingDN = "cn=x, OU=None, ou=Users,dc=example,dc=com"

// RFC 4511, 4.1.9: the matchedDN of noSuchObject is the name of the nearest
// entry above, as a shorter form of the DN that the client gave.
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
		"delete": {ldap.ApplicationDelRequest, &ldap.DeleteRequest{DN: missingDN}, "ou=Users,dc=example,dc=com"},
		"add":    {ldap.ApplicationAddRequest, &ldap.AddRequest{Entry: missingDN, Attributes: value}, "ou=Users,dc=example,dc=com"},
		"modify": {ldap.ApplicationModifyRequest, &ldap.ModifyRequest{Object: missingDN, Changes: []ldap.Modification{{
			Operation: ldap.ModifyOperationReplace, Attribute: ldap.Attribute{Type: "cn"},
		}}}, "ou=Users,dc=example,dc=com"},
		"search":         {ldap.ApplicationSearchRequest, searchOptions{base: missingDN}, "ou=Users,dc=example,dc=com"},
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
	code := root.request(ldap.ApplicationSearchRequest, searchOptions{base: "no name"})
	testutil.Equal(t, "result", code, ldap.ResultInvalidDNSyntax)
}
