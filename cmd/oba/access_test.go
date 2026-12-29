package main

import (
	"slices"
	"testing"

	"github.com/KilimcininKorOglu/oba/internal/config"
	"github.com/KilimcininKorOglu/oba/internal/ldap"
	"github.com/KilimcininKorOglu/oba/internal/server"
	"github.com/KilimcininKorOglu/oba/internal/testutil"
)

const (
	rootDN     = "cn=admin,dc=example,dc=com"
	rootPW     = "root-secret"
	aliceDN    = "uid=alice,ou=users,dc=example,dc=com"
	bobDN      = "uid=bob,ou=users,dc=example,dc=com"
	carolDN    = "uid=carol,ou=users,dc=example,dc=com"
	userSecret = "User-secret-1"
)

func userAttributes(uid string) map[string]string {
	return map[string]string{
		"objectClass": "inetOrgPerson", "uid": uid, "cn": uid, "sn": "Smith",
		"mail": uid + "@example.com", "userPassword": userSecret,
	}
}

// exampleRules are rules 1 to 3 of acl.example.yaml and the anonymous rule 4.
func exampleRules() []config.ACLRuleConfig {
	return []config.ACLRuleConfig{
		{Target: "*", Subject: rootDN, Rights: []string{"all"}},
		{Target: "dc=example,dc=com", Subject: "authenticated", Rights: []string{"read", "search"}},
		{
			Target: "ou=users,dc=example,dc=com", Subject: "self", Rights: []string{"read", "write"},
			Attributes: []string{"userPassword", "mail", "telephoneNumber", "description"},
		},
		{
			Target: "ou=users,dc=example,dc=com", Subject: "anonymous", Rights: []string{"search"},
			Attributes: []string{"cn", "uid", "mail"},
		},
	}
}

// newDirectoryServer returns a server with the users alice and bob.
func newDirectoryServer(t *testing.T, rules []config.ACLRuleConfig, options ...func(*config.Config)) *LDAPServer {
	t.Helper()
	cfg := config.DefaultConfig()
	cfg.Directory.BaseDN = "dc=example,dc=com"
	cfg.Directory.RootDN = rootDN
	cfg.Directory.RootPassword = rootPW
	cfg.Security.PasswordPolicy.Enabled = false
	cfg.Security.AllowPlaintextBind = true
	cfg.Logging.Level = "error"
	cfg.ACL.Rules = rules
	for _, option := range options {
		option(cfg)
	}
	srv := testutil.Must(newOfflineServer(cfg, t.TempDir()))(t)
	// As in a started server: it wakes an open search after new rules are in use.
	srv.workers.Go(srv.followValues)
	t.Cleanup(func() {
		srv.cancel()
		srv.workers.Wait() // Before the database closes
		testutil.NoError(t, srv.discard())
	})

	root := connectAs(t, srv, rootDN, rootPW)
	testutil.Equal(t, "add alice", root.add(aliceDN, userAttributes("alice")), ldap.ResultSuccess)
	testutil.Equal(t, "add bob", root.add(bobDN, userAttributes("bob")), ldap.ResultSuccess)
	return srv
}

// entriesOf returns all entries as the root account sees them, those below a
// referral included.
func entriesOf(t *testing.T, srv *LDAPServer) map[string]foundEntry {
	t.Helper()
	answer := connectAs(t, srv, rootDN, rootPW).searchWith(searchOptions{attributes: []string{"*", "+"}}, manage())
	testutil.Equal(t, "search as root", answer.code, ldap.ResultSuccess)
	testutil.Equal(t, "references with ManageDsaIT", len(answer.references), 0)
	entries := make(map[string]foundEntry)
	for _, entry := range answer.entries {
		entries[entry.dn] = entry
	}
	return entries
}

func checkRefusals(t *testing.T, srv *LDAPServer, c *ldapClient) {
	t.Helper()
	testutil.Equal(t, "add", c.add(carolDN, userAttributes("carol")), ldap.ResultInsufficientAccessRights)
	testutil.Equal(t, "modify", c.replace(bobDN, "mail", "x@example.com"), ldap.ResultInsufficientAccessRights)
	testutil.Equal(t, "password", c.replace(bobDN, "userPassword", "x"), ldap.ResultInsufficientAccessRights)
	testutil.Equal(t, "delete", c.delete(bobDN), ldap.ResultInsufficientAccessRights)

	entries := entriesOf(t, srv)
	testutil.Equal(t, "entries", len(entries), 5)
	if got := entries[bobDN].attributes["mail"]; !slices.Equal(got, []string{"bob@example.com"}) {
		t.Errorf("mail of bob = %v, want it unchanged", got)
	}
	testutil.Equal(t, "bob logs in", connect(t, srv).bind(bobDN, userSecret), ldap.ResultSuccess)
}

func TestAnonymousClientAccess(t *testing.T) {
	srv := newDirectoryServer(t, exampleRules())
	anonymous := connect(t, srv)

	entries, code := anonymous.search(searchOptions{equal: [2]string{"uid", "bob"}})
	testutil.Equal(t, "search", code, ldap.ResultSuccess)
	testutil.Equal(t, "found entries", len(entries), 1)
	testutil.Equal(t, "attributes without the read right", len(entries[bobDN].attributes), 0)

	checkRefusals(t, srv, anonymous)
}

func TestUserAccess(t *testing.T) {
	srv := newDirectoryServer(t, exampleRules())
	alice := connectAs(t, srv, aliceDN, userSecret)

	entries, code := alice.search(searchOptions{})
	testutil.Equal(t, "search", code, ldap.ResultSuccess)
	testutil.Equal(t, "found entries", len(entries), 5)
	testutil.Equal(t, "own password is shown", len(entries[aliceDN].attributes["userPassword"]), 0)

	checkRefusals(t, srv, alice)

	testutil.Equal(t, "own cn", alice.replace(aliceDN, "cn", "Mallory"), ldap.ResultInsufficientAccessRights)
	testutil.Equal(t, "own mail", alice.replace(aliceDN, "mail", "new@example.com"), ldap.ResultSuccess)
	testutil.Equal(t, "own password", alice.replace(aliceDN, "userPassword", "Other-secret-2"), ldap.ResultSuccess)
	own := entriesOf(t, srv)[aliceDN].attributes
	if !slices.Equal(own["cn"], []string{"alice"}) || !slices.Equal(own["mail"], []string{"new@example.com"}) {
		t.Errorf("cn = %v, mail = %v, want alice and new@example.com", own["cn"], own["mail"])
	}
	testutil.Equal(t, "login with the new password", connect(t, srv).bind(aliceDN, "Other-secret-2"), ldap.ResultSuccess)
	testutil.Equal(t, "login with the old password", connect(t, srv).bind(aliceDN, userSecret), ldap.ResultInvalidCredentials)
}

// docs/configuration.md: acl.defaultPolicy is deny. A server without rules has no
// other access than the one of the root account.
func TestServerWithoutRulesDeniesAccess(t *testing.T) {
	srv := newDirectoryServer(t, nil)
	for name, client := range map[string]*ldapClient{
		"anonymous": connect(t, srv),
		"alice":     connectAs(t, srv, aliceDN, userSecret),
	} {
		t.Run(name, func(t *testing.T) {
			entries, code := client.search(searchOptions{})
			testutil.Equal(t, "search", code, ldap.ResultNoSuchObject)
			testutil.Equal(t, "found entries", len(entries), 0)
			checkRefusals(t, srv, client)
		})
	}
}

// RFC 4511, 4.5.1.8: "*" selects the user attributes, "+" the operational
// attributes (RFC 3673), "1.1" none. Without a list the client gets the user
// attributes. RFC 4512 and RFC 4519 set the spelling of the names.
func TestSearchAttributeList(t *testing.T) {
	srv := newDirectoryServer(t, exampleRules())
	root := connectAs(t, srv, rootDN, rootPW)
	user := []string{"cn", "mail", "objectClass", "sn", "uid"}
	operational := []string{"createTimestamp", "creatorsName", "entryDN", "entryUUID", "modifiersName", "modifyTimestamp", "obaChangeIndex", "pwdChangedTime", "structuralObjectClass", "subschemaSubentry"}
	all := append(slices.Clone(user), operational...)
	slices.Sort(all)

	for _, tt := range []struct {
		name      string
		requested []string
		want      []string
	}{
		{"no list", nil, user},
		{"star", []string{"*"}, user},
		{"plus", []string{"+"}, operational},
		{"both", []string{"*", "+"}, all},
		{"names in any case", []string{"CN", "ENTRYUUID", "missing"}, []string{"cn", "entryUUID"}},
		{"other names", []string{"2.5.4.3", "surname"}, []string{"cn", "sn"}},
		{"supertype", []string{"name"}, []string{"cn", "sn"}},
		{"none", []string{"1.1"}, []string{}},
		{"password", []string{"userPassword"}, []string{}},
	} {
		t.Run(tt.name, func(t *testing.T) {
			entries, code := root.search(searchOptions{attributes: tt.requested, equal: [2]string{"uid", "alice"}})
			testutil.Equal(t, "result", code, ldap.ResultSuccess)
			testutil.Equal(t, "entries", len(entries), 1)
			if got := entries[aliceDN].names(); !slices.Equal(got, tt.want) {
				t.Errorf("attributes = %v, want %v", got, tt.want)
			}
		})
	}

	entries, _ := root.search(searchOptions{typesOnly: true, attributes: []string{"cn"}, equal: [2]string{"uid", "alice"}})
	if values, ok := entries[aliceDN].attributes["cn"]; !ok || len(values) != 0 {
		t.Errorf("typesOnly gives cn = %v (present %v), want the name without a value", values, ok)
	}
}

// RFC 4511, 4.5.1.4: at the size limit the client gets the entries up to the
// limit and the code sizeLimitExceeded.
func TestSearchSizeLimit(t *testing.T) {
	srv := newDirectoryServer(t, exampleRules())
	root := connectAs(t, srv, rootDN, rootPW)
	for limit, want := range map[int64]struct {
		entries int
		code    ldap.ResultCode
	}{
		2: {2, ldap.ResultSizeLimitExceeded},
		5: {5, ldap.ResultSuccess},
		0: {5, ldap.ResultSuccess},
	} {
		entries, code := root.search(searchOptions{sizeLimit: limit})
		testutil.Equal(t, "entries", len(entries), want.entries)
		testutil.Equal(t, "result", code, want.code)
	}
}

// receiveChanges reads n search results and fails on any other message.
func (c *ldapClient) receiveChanges(n int) []foundEntry {
	c.t.Helper()
	changes := make([]foundEntry, n)
	for i := range changes {
		changes[i] = parseEntry(c.t, c.receive())
	}
	return changes
}

// A persistent search shows a client only what a normal search shows it: the
// allowed entries that match the filter, with the allowed and requested
// attributes.
func TestPersistentSearchObeysAccessRules(t *testing.T) {
	srv := newDirectoryServer(t, append(exampleRules(), config.ACLRuleConfig{
		Target: "ou=groups,dc=example,dc=com", Subject: "anonymous", Rights: []string{"read", "search"},
		Attributes: []string{"cn"},
	}))
	control := ldap.Control{OID: server.PersistentSearchOID, Criticality: true}
	root := connectAs(t, srv, rootDN, rootPW)

	alice := connectAs(t, srv, aliceDN, userSecret)
	alice.send(ldap.ApplicationSearchRequest,
		searchOptions{attributes: []string{"mail", "userPassword"}, equal: [2]string{"sn", "Smith"}}.encode(), control)
	for _, entry := range alice.receiveChanges(2) {
		if got := entry.names(); !slices.Equal(got, []string{"mail"}) {
			t.Errorf("first results: attributes of %s = %v, want mail", entry.dn, got)
		}
	}

	anonymous := connect(t, srv)
	anonymous.send(ldap.ApplicationSearchRequest, searchOptions{equal: [2]string{"cn", "staff"}}.encode(), control)

	// The group does not match the filter of alice, and carol not the one of the
	// anonymous client. Each client gets only its own entry.
	waitFor(t, "both searches run", func() bool { return srv.persistentSearchHandler.ActiveSessions() == 2 })
	groupDN := "cn=staff,ou=groups,dc=example,dc=com"
	testutil.Equal(t, "add group", root.add(groupDN, map[string]string{
		"objectClass": "groupOfNames", "cn": "staff", "member": aliceDN,
	}), ldap.ResultSuccess)
	testutil.Equal(t, "add carol", root.add(carolDN, userAttributes("carol")), ldap.ResultSuccess)

	carol := alice.receiveChanges(1)[0]
	testutil.Equal(t, "change for alice", carol.dn, carolDN)
	if got := carol.names(); !slices.Equal(got, []string{"mail"}) {
		t.Errorf("change: attributes = %v, want mail", got)
	}
	group := anonymous.receiveChanges(1)[0]
	testutil.Equal(t, "change for the anonymous client", group.dn, groupDN)
	if got := group.names(); !slices.Equal(got, []string{"cn"}) {
		t.Errorf("change: attributes = %v, want cn", got)
	}
}

func TestPersistentSearchHidesDeletedEntries(t *testing.T) {
	srv := newDirectoryServer(t, []config.ACLRuleConfig{
		{Target: bobDN, Subject: aliceDN, Rights: []string{"search"}},
	})
	root := connectAs(t, srv, rootDN, rootPW)
	testutil.Equal(t, "add carol", root.add(carolDN, userAttributes("carol")), ldap.ResultSuccess)

	alice := connectAs(t, srv, aliceDN, userSecret)
	alice.send(ldap.ApplicationSearchRequest, searchOptions{}.encode(),
		ldap.Control{OID: server.PersistentSearchOID, Criticality: true})
	testutil.Equal(t, "first result", alice.receiveChanges(1)[0].dn, bobDN)

	testutil.Equal(t, "delete carol", root.delete(carolDN), ldap.ResultSuccess)
	testutil.Equal(t, "delete bob", root.delete(bobDN), ldap.ResultSuccess)
	testutil.Equal(t, "deleted entry", alice.receiveChanges(1)[0].dn, bobDN)
}

func TestDeleteOfNonLeafIsRefused(t *testing.T) {
	srv := newDirectoryServer(t, exampleRules())
	root := connectAs(t, srv, rootDN, rootPW)
	testutil.Equal(t, "delete ou=users", root.delete("ou=users,dc=example,dc=com"), ldap.ResultNotAllowedOnNonLeaf)
	testutil.Equal(t, "entries", len(entriesOf(t, srv)), 5)
}
