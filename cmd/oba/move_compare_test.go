package main

import (
	"maps"
	"slices"
	"testing"

	"github.com/KilimcininKorOglu/oba/internal/config"
	"github.com/KilimcininKorOglu/oba/internal/ldap"
	"github.com/KilimcininKorOglu/oba/internal/testutil"
)

func dnsOf(entries map[string]foundEntry) []string {
	return slices.Sorted(maps.Keys(entries))
}

// RFC 4511, 4.9.
func TestModifyDNOverLDAP(t *testing.T) {
	srv := newDirectoryServer(t, exampleRules())
	const newDN = "uid=robert,ou=team,ou=users,dc=example,dc=com"
	root := connectAs(t, srv, rootDN, rootPW)
	testutil.Equal(t, "add", root.add("ou=team,ou=users,dc=example,dc=com",
		map[string]string{"objectClass": "organizationalUnit"}), ldap.ResultSuccess)
	before := dnsOf(entriesOf(t, srv))

	move := &ldap.ModifyDNRequest{Entry: bobDN, NewRDN: "uid=Robert", DeleteOldRDN: true, NewSuperior: "ou=team,ou=users,dc=example,dc=com"}
	alice := connectAs(t, srv, aliceDN, userSecret)
	testutil.Equal(t, "move as alice", alice.request(ldap.ApplicationModifyDNRequest, move), ldap.ResultInsufficientAccessRights)

	for name, tt := range map[string]struct {
		entry, superior string
		want            ldap.ResultCode
		matched         string
	}{
		"missing entry":    {carolDN, "", ldap.ResultNoSuchObject, "ou=users,dc=example,dc=com"},
		"missing superior": {bobDN, "ou=x,ou=y,ou=Users,dc=example,dc=com", ldap.ResultNoSuchObject, "ou=Users,dc=example,dc=com"},
		"name in use":      {bobDN, "", ldap.ResultEntryAlreadyExists, ""},
	} {
		code, matched := root.requestResult(ldap.ApplicationModifyDNRequest,
			&ldap.ModifyDNRequest{Entry: tt.entry, NewRDN: "uid=alice", DeleteOldRDN: true, NewSuperior: tt.superior})
		testutil.Equal(t, name, code, tt.want)
		testutil.Equal(t, name+": matchedDN", matched, tt.matched)
	}
	if after := dnsOf(entriesOf(t, srv)); !slices.Equal(after, before) {
		t.Errorf("a refused move changed the directory: %v, want %v", after, before)
	}

	testutil.Equal(t, "move", root.request(ldap.ApplicationModifyDNRequest, move), ldap.ResultSuccess)
	entries := entriesOf(t, srv)
	if _, found := entries[bobDN]; found || !slices.Equal(entries[newDN].attributes["uid"], []string{"Robert"}) {
		t.Errorf("entries after the move = %v", entries)
	}
	testutil.Equal(t, "login under the new name", connect(t, srv).bind(newDN, userSecret), ldap.ResultSuccess)
}

// RFC 4511, 4.10, and the equality rules of RFC 4519.
func TestCompareOverLDAP(t *testing.T) {
	rules := append(exampleRules(), config.ACLRuleConfig{
		Target: "ou=users,dc=example,dc=com", Subject: aliceDN, Rights: []string{"compare"}, Attributes: []string{"mail"},
	})
	srv := newDirectoryServer(t, slices.Insert(rules, 0, rules[len(rules)-1]))
	clients := map[string]*ldapClient{
		"root":  connectAs(t, srv, rootDN, rootPW),
		"alice": connectAs(t, srv, aliceDN, userSecret),
	}
	for name, tt := range map[string]struct {
		client, dn, attribute, value string
		want                         ldap.ResultCode
	}{
		"equal":             {"root", bobDN, "mail", "bob@example.com", ldap.ResultCompareTrue},
		"another case":      {"root", bobDN, "MAIL", "Bob@Example.com", ldap.ResultCompareTrue},
		"different":         {"root", bobDN, "mail", "alice@example.com", ldap.ResultCompareFalse},
		"missing attribute": {"root", bobDN, "title", "Boss", ldap.ResultNoSuchAttribute},
		"missing entry":     {"root", carolDN, "mail", "x", ldap.ResultNoSuchObject},
		"password":          {"root", bobDN, "userPassword", userSecret, ldap.ResultCompareTrue},
		"wrong password":    {"root", bobDN, "userPassword", "wrong", ldap.ResultCompareFalse},
		"with the right":    {"alice", bobDN, "mail", "bob@example.com", ldap.ResultCompareTrue},
		"without the right": {"alice", bobDN, "userPassword", userSecret, ldap.ResultInsufficientAccessRights},
	} {
		code := clients[tt.client].request(ldap.ApplicationCompareRequest,
			&ldap.CompareRequest{DN: tt.dn, Attribute: tt.attribute, Value: []byte(tt.value)})
		testutil.Equal(t, name, code, tt.want)
	}
}
