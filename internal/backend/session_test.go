package backend

import (
	"context"
	"errors"
	"maps"
	"slices"
	"testing"
	"time"

	"github.com/KilimcininKorOglu/oba/internal/acl"
	"github.com/KilimcininKorOglu/oba/internal/filter"
	"github.com/KilimcininKorOglu/oba/internal/storage"
	"github.com/KilimcininKorOglu/oba/internal/testutil"
)

const (
	testUsersDN = "ou=users,dc=example,dc=com"
	testBaseDN  = "dc=example,dc=com"
	testCarolDN = "uid=carol,ou=users,dc=example,dc=com"
)

// newSecuredDirectory returns a directory with the given access rules. Rules are
// tried in their order, and access that no rule allows is denied.
func newSecuredDirectory(t *testing.T, rules ...*acl.ACL) *ObaBackend {
	t.Helper()
	b := newDirectory(t)
	config := acl.NewConfig()
	config.Rules = rules
	b.SetAccessPolicy(testutil.Must(acl.NewManager(&acl.ManagerConfig{EmbeddedConfig: config}))(t))
	return b
}

func subtree(dn string, f *filter.Filter) SearchRequest {
	return SearchRequest{BaseDN: dn, Scope: storage.ScopeSubtree, Filter: f}
}

func foundDNs(t *testing.T, s *Session, req SearchRequest) []string {
	t.Helper()
	entries := testutil.Must(s.Search(t.Context(), req))(t)
	dns := make([]string, len(entries))
	for i, entry := range entries {
		dns[i] = entry.DN
	}
	slices.Sort(dns)
	return dns
}

func checkRefused(t *testing.T, name string, err error) {
	t.Helper()
	if !errors.Is(err, ErrInsufficientAccess) {
		t.Errorf("%s = %v, want %v", name, err, ErrInsufficientAccess)
	}
}

// directoryState returns every stored attribute of every entry.
func directoryState(t *testing.T, b *ObaBackend) map[string]map[string][]string {
	t.Helper()
	state := make(map[string]map[string][]string)
	for _, entry := range testutil.Must(b.Search("", int(storage.ScopeSubtree), nil))(t) {
		state[entry.DN] = entry.Attributes
	}
	return state
}

// checkUnchanged runs fn and fails if fn changed the directory.
func checkUnchanged(t *testing.T, b *ObaBackend, fn func()) {
	t.Helper()
	before := directoryState(t, b)
	fn()
	after := directoryState(t, b)
	if !maps.EqualFunc(before, after, func(x, y map[string][]string) bool {
		return maps.EqualFunc(x, y, slices.Equal[[]string])
	}) {
		t.Errorf("the directory changed:\nbefore %v\nafter  %v", before, after)
	}
}

var setCN = []Modification{{Type: ModReplace, Attribute: "cn", Values: []string{"Changed"}}}

// docs/security.md: the default policy is deny. Without a rule only the root
// account of the configuration has access.
func TestWithoutRulesOnlyRootHasAccess(t *testing.T) {
	for name, b := range map[string]*ObaBackend{
		"no policy": newDirectory(t),
		"no rules":  newSecuredDirectory(t),
	} {
		t.Run(name, func(t *testing.T) {
			for _, user := range []string{"", testAliceDN} {
				s := b.As(user)
				testutil.Equal(t, "entries for "+user, len(foundDNs(t, s, subtree("", nil))), 0)
				checkUnchanged(t, b, func() {
					checkRefused(t, "add", s.Add(newUser(testCarolDN, "carol")))
					checkRefused(t, "modify", s.Modify(testBobDN, setCN))
					checkRefused(t, "delete", s.Delete(testBobDN))
					checkRefused(t, "rename", s.ModifyDN(&ModifyDNRequest{DN: testBobDN, NewRDN: "uid=rob"}))
					checkRefused(t, "unlock", s.UnlockAccount(testBobDN))
				})
				_, err := s.Compare(testBobDN, "cn", "bob")
				checkRefused(t, "compare", err)
				_, err = s.LockStatus(testBobDN)
				checkRefused(t, "lock status", err)
			}

			root := b.As(spacedRootDN)
			testutil.Equal(t, "entries for root", len(foundDNs(t, root, subtree("", nil))), 5)
			testutil.NoError(t, root.Add(newUser(testCarolDN, "carol")))
			testutil.NoError(t, root.Modify(testCarolDN, setCN))
			testutil.NoError(t, root.Delete(testCarolDN))
		})
	}
}

// A refusal does not tell if the entry exists.
func TestRefusalHidesMissingEntries(t *testing.T) {
	s := newSecuredDirectory(t).As(testAliceDN)
	const missing = "uid=nobody,ou=users,dc=example,dc=com"
	checkRefused(t, "modify", s.Modify(missing, setCN))
	checkRefused(t, "delete", s.Delete(missing))
	checkRefused(t, "rename", s.ModifyDN(&ModifyDNRequest{DN: missing, NewRDN: "uid=x"}))
	_, err := s.Compare(missing, "cn", "x")
	checkRefused(t, "compare", err)
	for _, dn := range []string{missing, testBobDN} {
		if _, err := s.Get(dn); !errors.Is(err, ErrEntryNotFound) {
			t.Errorf("Get(%q) = %v, want %v", dn, err, ErrEntryNotFound)
		}
	}
}

// Nobody reads a password, not even the root account. A filter must not find it
// either, because a client could then guess it.
func TestPasswordsAreNeverReturned(t *testing.T) {
	b := newSecuredDirectory(t, acl.NewACL("*", "*", acl.All))
	stored := storedPasswords(t, b, testAliceDN)[0]
	for _, name := range otherPasswordNames {
		testutil.NoError(t, b.Modify(testAliceDN, []Modification{
			{Type: ModReplace, Attribute: name, Values: []string{"Other-3"}},
		}))
	}
	for _, user := range []string{testRootDN, testAliceDN, ""} {
		s := b.As(user)
		for _, entry := range testutil.Must(s.Search(t.Context(), subtree("", nil)))(t) {
			for _, name := range append([]string{"userPassword"}, otherPasswordNames...) {
				if entry.HasAttribute(name) {
					t.Errorf("%q reads %s of %s", user, name, entry.DN)
				}
			}
		}
		for _, f := range []*filter.Filter{
			filter.NewPresentFilter("2.5.4.35"),
			filter.NewPresentFilter("userPassword"),
			filter.NewEqualityFilter("userPassword", []byte(stored)),
			filter.NewEqualityFilter("USERPASSWORD", []byte(stored)),
		} {
			testutil.Equal(t, "entries found by password", len(foundDNs(t, s, subtree("", f))), 0)
		}
	}
}

// acl.example.yaml: a rule with attributes covers only these attributes.
func TestSearchShowsOnlyAllowedAttributes(t *testing.T) {
	b := newSecuredDirectory(t,
		acl.NewACL(testUsersDN, "anonymous", acl.Search).WithAttributes("cn", "uid"),
		acl.NewACL(testUsersDN, "authenticated", acl.Read|acl.Search).WithAttributes("CN", "mail"),
	)
	testutil.NoError(t, b.Modify(testBobDN, []Modification{{Type: ModAdd, Attribute: "mail", Values: []string{"bob@example.com"}}}))

	// Search without read finds the entry and shows no attribute.
	anonymous := b.As("")
	bob := testutil.Must(anonymous.Search(t.Context(), subtree("", filter.NewEqualityFilter("uid", []byte("bob")))))(t)
	testutil.Equal(t, "entries", len(bob), 1)
	testutil.Equal(t, "attributes", len(bob[0].Attributes), 0)

	// A filter on an attribute without the search right finds nothing.
	for _, attribute := range []string{"mail", "sn"} {
		found := foundDNs(t, anonymous, subtree("", filter.NewPresentFilter(attribute)))
		testutil.Equal(t, "entries found by "+attribute, len(found), 0)
	}

	entry := testutil.Must(b.As(testAliceDN).Get(testBobDN))(t)
	names := slices.Sorted(maps.Keys(entry.Attributes))
	if !slices.Equal(names, []string{"cn", "mail"}) {
		t.Errorf("attributes = %v, want cn and mail", names)
	}
}

func TestSearchHidesDeniedEntries(t *testing.T) {
	b := newSecuredDirectory(t,
		acl.NewACL(testBobDN, "*", acl.All).WithDeny(true),
		acl.NewACL(testBaseDN, "authenticated", acl.Read|acl.Search),
	)
	want := []string{testBaseDN, "ou=groups," + testBaseDN, testUsersDN, testAliceDN}
	slices.Sort(want)
	if got := foundDNs(t, b.As(testAliceDN), subtree("", nil)); !slices.Equal(got, want) {
		t.Errorf("found %v, want %v", got, want)
	}
}

func TestSelfRule(t *testing.T) {
	b := newSecuredDirectory(t,
		acl.NewACL(testUsersDN, "self", acl.Read|acl.Write).WithAttributes("userPassword", "mail"),
		acl.NewACL(testBaseDN, "authenticated", acl.Read|acl.Search),
	)
	alice := b.As(testAliceDN)
	setMail := []Modification{{Type: ModReplace, Attribute: "Mail", Values: []string{"a@example.com"}}}
	setPassword := []Modification{{Type: ModReplace, Attribute: "userPassword", Values: []string{"New-secret-2"}}}

	testutil.NoError(t, alice.Modify(testAliceDN, setMail))
	testutil.NoError(t, alice.Modify(testAliceDN, setPassword))
	testutil.NoError(t, b.Bind(testAliceDN, "New-secret-2"))

	checkUnchanged(t, b, func() {
		checkRefused(t, "own cn", alice.Modify(testAliceDN, setCN))
		checkRefused(t, "own mail and cn", alice.Modify(testAliceDN, append(slices.Clone(setMail), setCN...)))
		checkRefused(t, "mail of bob", alice.Modify(testBobDN, setMail))
		checkRefused(t, "password of bob", alice.Modify(testBobDN, setPassword))
		checkRefused(t, "own entry", alice.Delete(testAliceDN))
	})
}

// A user with the right to write the own entry must not lift the lock that an
// administrator set. Only a rule that names the attribute can allow it.
func TestSelfRuleExcludesAccountState(t *testing.T) {
	b := newSecuredDirectory(t, acl.NewACL(testUsersDN, "self", acl.All))
	alice := b.As(testAliceDN)
	testutil.NoError(t, alice.Modify(testAliceDN, setCN))
	checkUnchanged(t, b, func() {
		for _, attribute := range []string{"obaDisabled", "pwdAccountLockedTime"} {
			checkRefused(t, attribute, alice.Modify(testAliceDN, []Modification{{Type: ModDelete, Attribute: attribute}}))
		}
		checkRefused(t, "unlock", alice.UnlockAccount(testAliceDN))
	})

	named := newSecuredDirectory(t, acl.NewACL(testUsersDN, "self", acl.Write).WithAttributes("obaDisabled"))
	testutil.NoError(t, named.As(testAliceDN).Modify(testAliceDN, []Modification{
		{Type: ModReplace, Attribute: "obaDisabled", Values: []string{"FALSE"}},
	}))
}

func TestAddNeedsTheRightForEveryAttribute(t *testing.T) {
	b := newSecuredDirectory(t, acl.NewACL(testUsersDN, testAliceDN, acl.Add).
		WithAttributes("objectClass", "uid", "cn", "sn", "userPassword"))
	alice := b.As(testAliceDN)

	extra := newUser(testCarolDN, "carol")
	extra.SetAttribute("mail", "carol@example.com")
	group := NewEntry("cn=staff,ou=groups,dc=example,dc=com")
	group.SetAttribute("objectClass", "groupOfNames")
	group.SetAttribute("cn", "staff")
	checkUnchanged(t, b, func() {
		checkRefused(t, "add with mail", alice.Add(extra))
		checkRefused(t, "add a group", alice.Add(group))
	})

	testutil.NoError(t, alice.Add(newUser(testCarolDN, "carol")))
	carol := testutil.Must(b.getEntry(testCarolDN))(t)
	testutil.Equal(t, "creatorsName", carol.GetFirstAttribute("creatorsName"), testAliceDN)
}

// A move takes an entry away and adds it elsewhere, so it needs both rights, for
// the whole subtree.
func TestMoveNeedsDeleteAndAdd(t *testing.T) {
	move := &ModifyDNRequest{DN: "ou=team,ou=users,dc=example,dc=com", NewRDN: "ou=crew"}
	const member = "uid=carol,ou=team,ou=users,dc=example,dc=com"
	build := func(t *testing.T, rules ...*acl.ACL) *ObaBackend {
		b := newSecuredDirectory(t, rules...)
		team := NewEntry(move.DN)
		team.SetAttribute("objectClass", "organizationalUnit")
		team.SetAttribute("ou", "team")
		testutil.NoError(t, b.Add(team))
		testutil.NoError(t, b.Add(newUser(member, "carol")))
		return b
	}
	allow := acl.NewACL(testUsersDN, testAliceDN, acl.Add|acl.Delete)
	for name, rules := range map[string][]*acl.ACL{
		"no add":           {acl.NewACL(testUsersDN, testAliceDN, acl.Delete)},
		"no delete":        {acl.NewACL(testUsersDN, testAliceDN, acl.Add)},
		"protected member": {acl.NewACL(member, "*", acl.Delete).WithDeny(true), allow},
		"protected target": {acl.NewACL("uid=carol,ou=crew,"+testUsersDN, "*", acl.Add).WithDeny(true), allow},
	} {
		t.Run(name, func(t *testing.T) {
			b := build(t, rules...)
			checkUnchanged(t, b, func() { checkRefused(t, "move", b.As(testAliceDN).ModifyDN(move)) })
		})
	}

	b := build(t, allow)
	testutil.NoError(t, b.As(testAliceDN).ModifyDN(move))
	testutil.Must(b.getEntry("uid=carol,ou=crew,ou=users,dc=example,dc=com"))(t)
}

func TestCompare(t *testing.T) {
	b := newSecuredDirectory(t, acl.NewACL(testUsersDN, testBobDN, acl.Compare).WithAttributes("cn", "userPassword"))
	bob := b.As(testBobDN)
	for _, tt := range []struct {
		attribute, value string
		want             bool
	}{
		{"cn", "alice", true},
		{"cn", "bob", false},
		{"userPassword", testUserPW, true},
		{"userPassword", "wrong", false},
		// The stored hash is no password.
		{"userPassword", storedPasswords(t, b, testAliceDN)[0], false},
	} {
		got := testutil.Must(bob.Compare(testAliceDN, tt.attribute, tt.value))(t)
		testutil.Equal(t, "compare "+tt.attribute+" with "+tt.value, got, tt.want)
	}
	_, err := bob.Compare(testAliceDN, "sn", "alice")
	checkRefused(t, "compare sn", err)
}

// A compare of a password is a login attempt, so it counts for the lockout.
func TestComparePasswordCountsForLockout(t *testing.T) {
	b := newSecuredDirectory(t, acl.NewACL(testUsersDN, testBobDN, acl.Compare))
	bob := b.As(testBobDN)
	for range 3 {
		testutil.Equal(t, "wrong password", testutil.Must(bob.Compare(testAliceDN, "userPassword", "wrong"))(t), false)
	}
	testutil.Equal(t, "locked", b.IsAccountLocked(testAliceDN), true)
	if _, err := bob.Compare(testAliceDN, "userPassword", testUserPW); !errors.Is(err, ErrAccountLocked) {
		t.Errorf("compare with a locked account = %v, want %v", err, ErrAccountLocked)
	}
}

// A search that nobody waits for any more must not read the rest of the directory.
func TestSearchStopsWithItsContext(t *testing.T) {
	b := newDirectory(t)
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	entries, err := b.As(testRootDN).Search(ctx, subtree("", nil))
	testutil.Equal(t, "entries", len(entries), 0)
	if !errors.Is(err, context.Canceled) {
		t.Errorf("error = %v, want %v", err, context.Canceled)
	}
}

// RFC 4511, 4.5.1.4 and 4.5.1.5: a search over a limit returns the entries found
// so far and tells that a limit ended it.
func TestSearchLimits(t *testing.T) {
	b := newDirectory(t)
	root := b.As(testRootDN)
	for limit, want := range map[int]int{1: 1, 4: 4, 5: 5, 0: 5} {
		req := subtree("", nil)
		req.SizeLimit = limit
		entries, err := root.Search(t.Context(), req)
		testutil.Equal(t, "entries", len(entries), want)
		if limited := limit != 0 && limit < 5; errors.Is(err, ErrSizeLimitExceeded) != limited || (err != nil) != limited {
			t.Errorf("limit %d: error %v", limit, err)
		}
	}

	req := subtree("", nil)
	req.TimeLimit = time.Nanosecond
	if _, err := root.Search(t.Context(), req); !errors.Is(err, ErrTimeLimitExceeded) {
		t.Errorf("search over the time limit = %v, want %v", err, ErrTimeLimitExceeded)
	}
}
