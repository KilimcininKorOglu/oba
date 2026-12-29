package backend

import (
	"errors"
	"slices"
	"testing"

	"github.com/KilimcininKorOglu/oba/internal/acl"
	"github.com/KilimcininKorOglu/oba/internal/filter"
	"github.com/KilimcininKorOglu/oba/internal/ldap"
	"github.com/KilimcininKorOglu/oba/internal/schema"
	"github.com/KilimcininKorOglu/oba/internal/storage"
	"github.com/KilimcininKorOglu/oba/internal/testutil"
)

func keyOf(t *testing.T, b *ObaBackend, dn string) schema.Key {
	t.Helper()
	return testutil.Must(b.ParseDN(dn))(t).Key()
}

// foundBelow returns the sorted DNs of the entries in the subtree.
func foundBelow(t *testing.T, b *ObaBackend, base string) []string {
	t.Helper()
	var dns []string
	for _, entry := range testutil.Must(b.As(testRootDN).Search(t.Context(), SearchRequest{BaseDN: base, Scope: storage.ScopeSubtree}))(t) {
		dns = append(dns, entry.DN)
	}
	slices.Sort(dns)
	return dns
}

func checkDNs(t *testing.T, name string, got []string, want ...string) {
	t.Helper()
	slices.Sort(want)
	if !slices.Equal(got, want) {
		t.Errorf("%s = %q, want %q", name, got, want)
	}
}

// RFC 4514, 2.4 and 3, and RFC 4517, 4.2.15: these texts all name one entry.
func TestEverySpellingNamesOneEntry(t *testing.T) {
	const written = `CN=Big\, Box+serialNumber=A1,` + testBaseDN
	b := newDirectory(t)
	root := b.As(testRootDN)
	testutil.NoError(t, b.Add(device(written)))
	for _, dn := range []string{
		written,
		`cn=big\2C box+serialnumber=a1,` + testBaseDN,
		`serialNumber=A1+cn=Big\, Box,` + testBaseDN,
		`2.5.4.3=Big\, Box+2.5.4.5=A1,` + testBaseDN,
		`commonName=big\,  box + serialNumber=a1 , DC=Example , DC=Com`,
		`cn=\20Big\, Box\20+serialNumber=A1,` + testBaseDN,
		`cn=#0C084269672C20426F78+serialNumber=A1,` + testBaseDN,
	} {
		t.Run(dn, func(t *testing.T) {
			testutil.Equal(t, "DN of the entry", testutil.Must(root.Get(dn))(t).DN, written)
			testutil.Equal(t, "exists", testutil.Must(root.Exists(dn))(t), true)
			checkDNs(t, "search", foundBelow(t, b, dn), written)
			testutil.NoError(t, root.Modify(dn, []Modification{change(ModReplace, "description", dn)}))
			checkValues(t, b, written, "description", dn)
			checkUnchanged(t, b, func() {
				if err := b.Add(device(dn)); !errors.Is(err, ErrEntryExists) {
					t.Errorf("second add = %v, want %v", err, ErrEntryExists)
				}
			})
			found := testutil.Must(root.Search(t.Context(), SearchRequest{
				BaseDN: testBaseDN, Scope: storage.ScopeSubtree, Filter: filter.NewEqualityFilter("entryDN", []byte(dn)),
			}))(t)
			testutil.Equal(t, "found by entryDN", len(found), 1)
		})
	}
	testutil.NoError(t, root.Delete(`serialNumber=a1+cn=big\2c box,`+testBaseDN))
	testutil.Equal(t, "exists after the delete", testutil.Must(root.Exists(written))(t), false)
}

// The form that compares a number is no text for a client.
func TestDNsAreShownAsWritten(t *testing.T) {
	const parent, child = "uidNumber=1000,ou=users,dc=example,dc=com", "cn=Çağrı \\+ Co,uidNumber=1000,ou=users,dc=example,dc=com"
	b := newSecuredDirectory(t, acl.NewACL(testBaseDN, "authenticated", acl.All))
	account := newUser(parent, "number")
	account.SetAttribute("objectClass", "inetOrgPerson", "posixAccount")
	account.SetAttribute("gidNumber", "1000")
	account.SetAttribute("homeDirectory", "/home/number")
	testutil.NoError(t, b.Add(account))
	testutil.NoError(t, b.As(parent).Add(device(child)))
	entry := testutil.Must(b.As(testRootDN).Get(child))(t)
	testutil.Equal(t, "DN", entry.DN, child)
	testutil.Equal(t, "creatorsName", entry.GetFirstAttribute("creatorsName"), parent)
	testutil.Equal(t, "matched DN", testutil.Must(b.As(testRootDN).MatchedDN("cn=x,UIDNUMBER=1000,ou=Users,dc=example,dc=com"))(t), parent)
	checkDNs(t, "subtree", foundBelow(t, b, parent), parent, child)
}

// RFC 4511, 4.9: the entries below move along. Their own names stay as written.
func TestMoveKeepsTheNamesBelow(t *testing.T) {
	b := newDirectory(t)
	const old = `cn=Big\, Box,` + testBaseDN
	testutil.NoError(t, b.Add(device(old)))
	testutil.NoError(t, b.Add(device(`cn=In\2Cner,CN=big\2C box,`+testBaseDN)))
	testutil.NoError(t, b.Add(device(`cn=Deep,cn=in\,ner,`+old)))
	move := func(dn, newRDN, superior, want string) {
		t.Helper()
		req := &ModifyDNRequest{DN: dn, NewRDN: newRDN, NewSuperior: superior, DeleteOldRDN: true}
		testutil.Equal(t, "announced DN", keyOf(t, b, testutil.Must(b.MovedDN(req))(t)), keyOf(t, b, want))
		testutil.NoError(t, b.ModifyDN(req))
		checkDNs(t, "tree", foundBelow(t, b, want), want, `cn=In\2Cner,`+want, `cn=Deep,cn=In\2Cner,`+want)
	}
	move(`CN=BIG\2c BOX,`+testBaseDN, "cn=Crate", "", "cn=Crate,"+testBaseDN)
	testutil.Equal(t, "old name exists", testutil.Must(b.As(testRootDN).Exists(old))(t), false)
	// The name stays the same for the database, but its text changes.
	move("cn=crate,"+testBaseDN, "CN=CRATE", "", "CN=CRATE,"+testBaseDN)
	move("cn=crate,"+testBaseDN, "cn=Crate", "OU=Users,"+testBaseDN, "cn=Crate,ou=users,"+testBaseDN)
}

// RFC 4511, 4.1.3 and A.2: a text that is no DN gives invalidDNSyntax.
func TestInvalidDNsAreRefused(t *testing.T) {
	b := newDirectory(t)
	root := b.As(testRootDN)
	for _, dn := range []string{
		"cn=d1,,ou=users," + testBaseDN, "cn=d1," + testBaseDN + ",", "cn", "=d1," + testBaseDN, "c n=d1," + testBaseDN,
		`cn=d1\,` + testBaseDN + `\`, `cn=d1\zz,` + testBaseDN, "cn=#0g," + testBaseDN, "cn=a+," + testBaseDN,
		"unknownType=a," + testBaseDN, "cn=a;b," + testBaseDN, "cn=\xff," + testBaseDN, "1.02.3=a," + testBaseDN,
	} {
		t.Run(dn, func(t *testing.T) {
			_, compareErr := root.Compare(dn, "cn", "x")
			_, searchErr := root.Search(t.Context(), SearchRequest{BaseDN: dn, Scope: storage.ScopeSubtree})
			_, watchErr := b.Watch(dn, storage.ScopeSubtree)
			checkUnchanged(t, b, func() {
				for name, err := range map[string]error{
					"compare":  compareErr,
					"search":   searchErr,
					"watch":    watchErr,
					"add":      root.Add(device(dn)),
					"modify":   root.Modify(dn, []Modification{change(ModReplace, "description", "x")}),
					"delete":   root.Delete(dn),
					"rename":   root.ModifyDN(&ModifyDNRequest{DN: dn, NewRDN: "cn=x"}),
					"superior": root.ModifyDN(&ModifyDNRequest{DN: testAliceDN, NewRDN: "uid=alice", NewSuperior: dn}),
				} {
					if !errors.Is(err, ErrInvalidDN) {
						t.Errorf("%s = %v, want %v", name, err, ErrInvalidDN)
					}
				}
			})
		})
	}
	checkUnchanged(t, b, func() {
		// RFC 4514, 3 allows an empty value, but RFC 4517, 3.3.6 no empty cn.
		code, _ := LDAPResult(root.Add(device("cn=," + testBaseDN)))
		testutil.Equal(t, "add with an empty name", code, ldap.ResultInvalidAttributeSyntax)
		for _, rdn := range []string{"", "cn=a,cn=b", "cn", "cn=a+"} {
			if err := root.ModifyDN(&ModifyDNRequest{DN: testAliceDN, NewRDN: rdn}); !errors.Is(err, ErrInvalidDN) {
				t.Errorf("rename to %q = %v, want %v", rdn, err, ErrInvalidDN)
			}
		}
	})
}
