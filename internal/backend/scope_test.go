package backend

import (
	"slices"
	"testing"

	"github.com/KilimcininKorOglu/oba/internal/filter"
	"github.com/KilimcininKorOglu/oba/internal/storage"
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
	s := newEmptyStore(t)
	b := s.backend(nil)
	for _, dn := range []string{base, users, alice} {
		entry := storage.NewEntry(dn)
		entry.SetStringAttribute("objectclass", "top")
		s.put(entry)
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

// RFC 4512, 2.3.2: the root of the tree is above all entries and is no entry. An
// entry directly below it has a name of one part.
func TestSearchFromTheRoot(t *testing.T) {
	s := newEmptyStore(t)
	b := s.backend(nil)
	for _, dn := range []string{"o=company", "ou=users,o=company"} {
		entry := storage.NewEntry(dn)
		entry.SetStringAttribute("objectclass", "top")
		s.put(entry)
	}
	for scope, want := range map[storage.Scope][]string{
		storage.ScopeBase:     nil,
		storage.ScopeOneLevel: {"o=company"},
		storage.ScopeSubtree:  {"o=company", "ou=users,o=company"},
	} {
		for name, f := range map[string]*filter.Filter{
			"no filter": nil, "scan": filter.NewPresentFilter("objectclass"), "index": filter.NewEqualityFilter("objectclass", []byte("top")),
		} {
			var dns []string
			for _, entry := range testutil.Must(b.Search("", int(scope), f))(t) {
				dns = append(dns, entry.DN)
			}
			slices.Sort(dns)
			if !slices.Equal(dns, want) {
				t.Errorf("scope %d with %s: DNs = %v, want %v", scope, name, dns, want)
			}
		}
	}
}
