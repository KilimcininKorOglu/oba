package acl

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/KilimcininKorOglu/oba/internal/testutil"
	"github.com/KilimcininKorOglu/oba/internal/value"
)

// docs/ldap-design.md, "Work in the Name of Another User": only a rule that names
// the right gives it.
func TestProxyRight(t *testing.T) {
	proxy := NewACL(usersDN, bobDN, Proxy)
	for name, tt := range map[string]struct {
		rules []*ACL
		want  bool
	}{
		"rule":                       {[]*ACL{proxy}, true},
		"all":                        {[]*ACL{NewACL("*", bobDN, All)}, false},
		"all and proxy":              {[]*ACL{NewACL("*", bobDN, All|Proxy)}, true},
		"no rule":                    {nil, false},
		"deny first":                 {[]*ACL{NewACL(aliceDN, bobDN, Proxy).WithDeny(true), proxy}, false},
		"deny of all rights first":   {[]*ACL{NewACL(aliceDN, bobDN, All).WithDeny(true), proxy}, true},
		"other target":               {[]*ACL{NewACL(groupsDN, bobDN, Proxy)}, false},
		"other subject":              {[]*ACL{NewACL(usersDN, adminDN, Proxy)}, false},
		"right does not give others": {[]*ACL{proxy}, true},
	} {
		access := accessOf(t, bobDN, aliceDN, tt.rules...)
		testutil.Equal(t, name, access.AllowsProxy(), tt.want)
	}
	testutil.Equal(t, "read with proxy alone", accessOf(t, bobDN, aliceDN, proxy).Allows(Read), false)
	testutil.Equal(t, "full access", FullAccess().AllowsProxy(), false)
}

// A rule keeps its rights in the file, in the database and in the REST API.
func TestRightsKeepTheirNames(t *testing.T) {
	for names, want := range map[string]Right{
		"all": All, "all proxy": All | Proxy, "proxy": Proxy, "read proxy": Read | Proxy, "read compare": Read | Compare,
	} {
		rights := testutil.Must(ParseRights(strings.Fields(names)))(t)
		testutil.Equal(t, names, rights, want)
		testutil.Equal(t, "names of "+names, strings.Join(rights.Names(), " "), names)

		var stored ACL
		testutil.NoError(t, json.Unmarshal(testutil.Must(json.Marshal(NewACL(usersDN, bobDN, rights)))(t), &stored))
		testutil.Equal(t, "stored "+names, stored.Rights, want)

		path := createTempACLFile(t, storedTestFile)
		m := startManager(t, path, &value.Memory{})
		testutil.NoError(t, m.Change(InsertRule(NewACL(usersDN, bobDN, rights), 0)))
		saved := testutil.Must(LoadFromFile(path))(t)
		testutil.Equal(t, "file with "+names, saved.Rules[0].Rights, want)
	}
}
