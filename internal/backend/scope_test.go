package backend

import (
	"slices"
	"testing"

	"github.com/KilimcininKorOglu/oba/internal/filter"
	"github.com/KilimcininKorOglu/oba/internal/storage"
	"github.com/KilimcininKorOglu/oba/internal/storage/engine"
	"github.com/KilimcininKorOglu/oba/internal/testutil"
)

// RFC 4511 section 4.5.1.2: baseObject is only the base entry and singleLevel is
// only its direct children. An LDAP search always has a filter, and the filter
// must not widen the scope.
func TestSearchKeepsScopeWithFilter(t *testing.T) {
	const (
		base  = "dc=example,dc=com"
		users = "ou=users,dc=example,dc=com"
		alice = "uid=alice,ou=users,dc=example,dc=com"
	)
	db := testutil.Must(engine.Open(t.TempDir(), storage.DefaultEngineOptions()))(t)
	defer testutil.Close(t, db)
	b := NewBackend(db, nil)
	for _, dn := range []string{base, users, alice} {
		entry := NewEntry(dn)
		entry.SetAttribute("objectclass", "top")
		testutil.NoError(t, b.Add(entry))
	}

	tests := []struct {
		name   string
		scope  storage.Scope
		filter *filter.Filter
		want   []string
	}{
		{"base", storage.ScopeBase, filter.NewPresentFilter("objectclass"), []string{base}},
		{"one level", storage.ScopeOneLevel, filter.NewPresentFilter("objectclass"), []string{users}},
		{"subtree", storage.ScopeSubtree, filter.NewPresentFilter("objectclass"), []string{base, users, alice}},
		{"base without a match", storage.ScopeBase, filter.NewPresentFilter("mail"), nil},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			var dns []string
			for _, entry := range testutil.Must(b.Search(base, int(tt.scope), tt.filter))(t) {
				dns = append(dns, entry.DN)
			}
			slices.Sort(dns)
			if !slices.Equal(dns, tt.want) {
				t.Errorf("DNs = %v, want %v", dns, tt.want)
			}
		})
	}
}
