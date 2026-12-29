package main

import (
	"slices"
	"testing"

	"github.com/KilimcininKorOglu/oba/internal/config"
	"github.com/KilimcininKorOglu/oba/internal/ldap"
	"github.com/KilimcininKorOglu/oba/internal/testutil"
)

const (
	groupsDN = "ou=groups,dc=example,dc=com"
	staffDN  = "cn=staff,dc=example,dc=com"
)

// newAliasServer returns a server with these aliases below ou=groups, and with
// cn=staff for ou=users at the top.
func newAliasServer(t *testing.T, rules []config.ACLRuleConfig, aliases map[string]string) *LDAPServer {
	t.Helper()
	srv := newDirectoryServer(t, rules)
	root := connectAs(t, srv, rootDN, rootPW)
	addAlias(root, staffDN, usersDN)
	for name, target := range aliases {
		addAlias(root, "cn="+name+","+groupsDN, target)
	}
	return srv
}

func addAlias(c *ldapClient, dn, target string) {
	c.t.Helper()
	code, reason := c.addWithReason(dn, map[string][]string{
		"objectClass": {"alias", "extensibleObject"}, "aliasedObjectName": {target},
	})
	testutil.Equal(c.t, "add "+dn+" ("+reason+")", code, ldap.ResultSuccess)
}

// checkFound searches and compares the found names, without their order. It also
// finds a name that comes twice.
func checkFound(t *testing.T, c *ldapClient, options searchOptions, want ...string) {
	t.Helper()
	answer := c.searchWith(options)
	testutil.Equal(t, "result", answer.code, ldap.ResultSuccess)
	slices.Sort(answer.dns)
	slices.Sort(want)
	if !slices.Equal(answer.dns, want) {
		t.Errorf("found %q, want %q", answer.dns, want)
	}
}

// RFC 4511, 4.5.1.3: derefFindingBaseObj replaces the aliases in the base,
// derefInSearching those below it, and derefAlways both. RFC 4512, 2.6: an alias
// can also stand within a name.
func TestSearchFollowsAliases(t *testing.T) {
	c := connectAs(t, newAliasServer(t, nil, map[string]string{
		"boss":  aliceDN,
		"chief": "cn=boss," + groupsDN,
		"gone":  "uid=nobody," + usersDN,
		"ring1": "cn=ring2," + groupsDN,
		"ring2": "cn=ring1," + groupsDN,
	}), rootDN, rootPW)
	uidAlice := [2]string{"uid", "alice"}
	for name, tt := range map[string]struct {
		options searchOptions
		want    []string
	}{
		"never, base":                 {searchOptions{base: staffDN}, []string{staffDN}},
		"in searching, base":          {searchOptions{base: staffDN, aliases: ldap.DerefInSearching}, []string{staffDN}},
		"finding, base":               {searchOptions{base: staffDN, aliases: ldap.DerefFindingBaseObj}, []string{usersDN, aliceDN, bobDN}},
		"always, within the base":     {searchOptions{base: "uid=alice," + staffDN, baseOnly: true, aliases: ldap.DerefAlways}, []string{aliceDN}},
		"finding, two aliases":        {searchOptions{base: "cn=chief," + groupsDN, aliases: ldap.DerefFindingBaseObj}, []string{aliceDN}},
		"never, below":                {searchOptions{base: groupsDN, equal: uidAlice}, nil},
		"finding, below":              {searchOptions{base: groupsDN, equal: uidAlice, aliases: ldap.DerefFindingBaseObj}, nil},
		"in searching, with a filter": {searchOptions{base: groupsDN, equal: uidAlice, aliases: ldap.DerefInSearching}, []string{aliceDN}},
		"in searching, below":         {searchOptions{base: groupsDN, aliases: ldap.DerefInSearching}, []string{groupsDN, aliceDN}},
		"always, one level":           {searchOptions{base: groupsDN, oneLevel: true, aliases: ldap.DerefAlways}, []string{aliceDN}},
		"in searching, base alone":    {searchOptions{base: groupsDN, baseOnly: true, aliases: ldap.DerefInSearching}, []string{groupsDN}},
		"targets in the scope":        {searchOptions{aliases: ldap.DerefAlways}, []string{"dc=example,dc=com", groupsDN, usersDN, aliceDN, bobDN}},
	} {
		t.Run(name, func(t *testing.T) { checkFound(t, c, tt.options, tt.want...) })
	}
}

// RFC 4511, 4.5.1.3: the targets of a subtree search are subtrees, and those of a
// search of one level only the objects. An entry comes once, also when more
// aliases lead to it, and the limits count it once.
func TestAliasTargetsAreSearchedOnce(t *testing.T) {
	c := connectAs(t, newAliasServer(t, nil, map[string]string{
		"all":   usersDN,
		"boss":  aliceDN,
		"boss2": aliceDN,
		"back":  groupsDN,
	}), rootDN, rootPW)
	subtree := searchOptions{base: groupsDN, aliases: ldap.DerefAlways}
	checkFound(t, c, subtree, groupsDN, usersDN, aliceDN, bobDN)
	one := subtree
	one.oneLevel = true
	checkFound(t, c, one, groupsDN, usersDN, aliceDN)

	subtree.sizeLimit = 4
	testutil.Equal(t, "size limit of the result", c.searchWith(subtree).code, ldap.ResultSuccess)
	subtree.sizeLimit = 3
	testutil.Equal(t, "smaller size limit", c.searchWith(subtree).code, ldap.ResultSizeLimitExceeded)

	subtree.sizeLimit = 0
	cookie := c.expectPage("first page", c.page(subtree, 3, nil), 3, true)
	c.expectPage("last page", c.page(subtree, 3, cookie), 1, false)
}

// RFC 4511, appendix A: aliasProblem (33) for an alias that names no object,
// aliasDereferencingProblem (36) when access is denied, loopDetect (54) for a loop.
// 4.1.9: the matchedDN is the last entry on the way, as far as the user may know
// it. A hidden entry gives the same answer as a missing one.
func TestAliasProblemsOfTheBase(t *testing.T) {
	groupRule := func(subject string, attributes ...string) config.ACLRuleConfig {
		return config.ACLRuleConfig{Target: groupsDN, Subject: subject, Rights: []string{"read", "search"}, Attributes: attributes}
	}
	srv := newAliasServer(t, []config.ACLRuleConfig{groupRule(aliceDN), groupRule(bobDN, "cn", "objectClass")}, map[string]string{
		"bob":   bobDN,
		"gone":  "uid=nobody," + usersDN,
		"ring1": "cn=ring2," + groupsDN,
		"ring2": "cn=ring1," + groupsDN,
	})
	clients := map[string]*ldapClient{
		"root":  connectAs(t, srv, rootDN, rootPW),
		"alice": connectAs(t, srv, aliceDN, userSecret),
		"bob":   connectAs(t, srv, bobDN, userSecret),
	}
	gone, bob := "cn=gone,"+groupsDN, "cn=bob,"+groupsDN
	for name, tt := range map[string]struct {
		client, base string
		code         ldap.ResultCode
		matched      string
	}{
		"missing target":            {"root", gone, 33, gone},
		"below a missing target":    {"root", "cn=x," + gone, 33, gone},
		"missing below the target":  {"root", "uid=carol," + staffDN, 32, usersDN},
		"missing target, user":      {"alice", gone, 33, gone},
		"hidden target":             {"alice", bob, 33, bob},
		"below a hidden target":     {"alice", "cn=x," + bob, 33, bob},
		"hidden alias":              {"alice", staffDN, 32, ""},
		"missing entry":             {"alice", "cn=other,dc=example,dc=com", 32, ""},
		"unreadable target":         {"bob", bob, 36, bob},
		"unreadable missing target": {"bob", gone, 36, gone},
	} {
		c := clients[tt.client]
		code, matched := c.requestResult(ldap.ApplicationSearchRequest, searchOptions{base: tt.base, aliases: ldap.DerefAlways})
		testutil.Equal(t, name, code, tt.code)
		testutil.Equal(t, name+": matchedDN", matched, tt.matched)
	}
	code, _ := clients["root"].requestResult(ldap.ApplicationSearchRequest,
		searchOptions{base: "cn=ring1," + groupsDN, aliases: ldap.DerefAlways})
	testutil.Equal(t, "loop", code, ldap.ResultLoopDetect)
}

// The rules of the target decide what the user sees there. An alias whose target
// the user may not read is not followed.
func TestAliasesGiveNoAccess(t *testing.T) {
	srv := newAliasServer(t, []config.ACLRuleConfig{
		{Target: groupsDN, Subject: aliceDN, Rights: []string{"read", "search"}},
		{Target: groupsDN, Subject: bobDN, Rights: []string{"read", "search"}, Attributes: []string{"cn", "objectClass"}},
		{Target: aliceDN, Subject: "authenticated", Rights: []string{"read", "search"}, Attributes: []string{"cn", "objectClass"}},
	}, map[string]string{"all": usersDN})

	alice := connectAs(t, srv, aliceDN, userSecret)
	options := searchOptions{base: groupsDN, aliases: ldap.DerefInSearching}
	checkFound(t, alice, options, groupsDN, aliceDN)
	for _, entry := range alice.searchWith(options).entries {
		if names := entry.names(); entry.dn == aliceDN && !slices.Equal(names, []string{"cn", "objectClass"}) {
			t.Errorf("attributes of the target = %q, want cn and objectClass", names)
		}
	}
	checkFound(t, connectAs(t, srv, bobDN, userSecret), options, groupsDN)
}

// RFC 4511, 4.5.1.3: only a search dereferences. RFC 4512, 2.6: an alias has no
// entries below it.
func TestOtherOperationsDoNotFollowAliases(t *testing.T) {
	boss := "cn=boss," + groupsDN
	srv := newAliasServer(t, nil, map[string]string{"boss": aliceDN, "other": bobDN})
	root := connectAs(t, srv, rootDN, rootPW)
	before := entriesOf(t, srv)

	aliceBelow := "uid=alice," + staffDN
	testutil.Equal(t, "bind", connect(t, srv).bind(aliceBelow, userSecret), ldap.ResultInvalidCredentials)
	testutil.Equal(t, "bind to an alias", connect(t, srv).bind(boss, userSecret), ldap.ResultInvalidCredentials)
	testutil.Equal(t, "compare", root.request(ldap.ApplicationCompareRequest,
		&ldap.CompareRequest{DN: boss, Attribute: "uid", Value: []byte("alice")}), ldap.ResultNoSuchAttribute)
	testutil.Equal(t, "modify", root.replace(aliceBelow, "mail", "x@example.com"), ldap.ResultNoSuchObject)
	testutil.Equal(t, "delete", root.delete(aliceBelow), ldap.ResultNoSuchObject)
	testutil.Equal(t, "add below an alias", root.add("uid=carol,"+staffDN, userAttributes("carol")), ldap.ResultNamingViolation)
	testutil.Equal(t, "add a device below an alias", root.add("cn=a,"+boss,
		map[string]string{"objectClass": "device"}), ldap.ResultAliasProblem)
	testutil.Equal(t, "move below an alias", root.request(ldap.ApplicationModifyDNRequest,
		&ldap.ModifyDNRequest{Entry: "cn=other," + groupsDN, NewRDN: "cn=other", NewSuperior: boss}), ldap.ResultAliasProblem)
	testutil.Equal(t, "turn an entry into an alias", root.replace(usersDN, "objectClass", "alias"), ldap.ResultObjectClassModsProhibited)

	after := entriesOf(t, srv)
	testutil.Equal(t, "entries", len(after), len(before))
	for dn, entry := range before {
		if !slices.Equal(after[dn].attributes["modifyTimestamp"], entry.attributes["modifyTimestamp"]) || after[dn].dn != dn {
			t.Errorf("%s changed", dn)
		}
	}
	testutil.Equal(t, "delete the alias", root.delete(boss), ldap.ResultSuccess)
	testutil.Equal(t, "alice stays", mailOf(t, srv, aliceDN), "alice@example.com")
}

func TestPersistentSearchFollowsTheBase(t *testing.T) {
	srv := newAliasServer(t, nil, nil)
	c := connectAs(t, srv, rootDN, rootPW)
	c.send(ldap.ApplicationSearchRequest,
		searchOptions{base: staffDN, equal: [2]string{"uid", "bob"}, aliases: ldap.DerefFindingBaseObj}.encode(), persistentSearch())
	testutil.Equal(t, "first result", c.receiveChanges(1)[0].dn, bobDN)
	testutil.Equal(t, "modify", connectAs(t, srv, rootDN, rootPW).replace(bobDN, "mail", "new@example.com"), ldap.ResultSuccess)
	testutil.Equal(t, "change", c.receiveChanges(1)[0].dn, bobDN)
}
