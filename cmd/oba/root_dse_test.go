package main

import (
	"slices"
	"testing"

	"github.com/KilimcininKorOglu/oba/internal/ldap"
	"github.com/KilimcininKorOglu/oba/internal/server"
	"github.com/KilimcininKorOglu/oba/internal/testutil"
)

// RFC 4512, 5.1: the root DSE tells every client what the server serves.
// Clients and health checks read it before a login, so no access rule hides it.
func TestAnonymousReadsRootDSE(t *testing.T) {
	c := connect(t, newDirectoryServer(t, nil))

	entries, code := c.search(searchOptions{rootDSE: true})
	testutil.Equal(t, "result", code, ldap.ResultSuccess)
	dse, found := entries[""]
	if !found || len(entries) != 1 {
		t.Fatalf("found %v, want only the root DSE", entries)
	}
	for name, want := range map[string][]string{
		"namingContexts":       {"dc=example,dc=com"},
		"supportedLDAPVersion": {"3"},
		"subschemaSubentry":    {"cn=subschema"},
		"supportedControl":     {server.PersistentSearchOID},
		// RFC 4526, 2: true and false filters. RFC 3866, 4: language tags and
		// language ranges.
		"supportedFeatures": {"1.3.6.1.4.1.4203.1.5.3", "1.3.6.1.4.1.4203.1.5.4", "1.3.6.1.4.1.4203.1.5.5"},
	} {
		if !slices.Equal(dse.attributes[name], want) {
			t.Errorf("%s = %v, want %s", name, dse.attributes[name], want)
		}
	}

	entries, code = c.search(searchOptions{rootDSE: true, attributes: []string{"namingcontexts"}})
	testutil.Equal(t, "result for one attribute", code, ldap.ResultSuccess)
	if names := entries[""].names(); !slices.Equal(names, []string{"namingContexts"}) {
		t.Errorf("attributes = %v, want only namingContexts", names)
	}

	// The directory itself stays hidden.
	entries, code = c.search(searchOptions{})
	testutil.Equal(t, "directory search", code, ldap.ResultNoSuchObject)
	testutil.Equal(t, "entries for an anonymous client", len(entries), 0)
}
