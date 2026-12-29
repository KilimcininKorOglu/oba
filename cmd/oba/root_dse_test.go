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

	entries, code := c.search(searchOptions{rootDSE: true, attributes: []string{"*", "+"}})
	testutil.Equal(t, "result", code, ldap.ResultSuccess)
	dse, found := entries[""]
	if !found || len(entries) != 1 {
		t.Fatalf("found %v, want only the root DSE", entries)
	}
	for name, want := range map[string][]string{
		"objectClass":          {"top"},
		"namingContexts":       {"dc=example,dc=com"},
		"supportedLDAPVersion": {"3"},
		"subschemaSubentry":    {"cn=subschema"},
		// RFC 2696, 2: paged results. RFC 2891, 1.1: sorting. RFC 4528, 4:
		// assertion. RFC 4527, 5: pre-read and post-read. RFC 3296, 3: ManageDsaIT.
		// RFC 5805, 3.1: transactions. RFC 4370, 3: proxied authorization.
		// RFC 4533, 2.2: synchronization. The last one is the persistent search.
		"supportedControl": {
			"1.2.840.113556.1.4.319", "1.2.840.113556.1.4.473", "1.3.6.1.1.12", "1.3.6.1.1.13.1", "1.3.6.1.1.13.2",
			"1.3.6.1.1.21.2", syncRequest, "2.16.840.1.113730.3.4.18", "2.16.840.1.113730.3.4.2", server.PersistentSearchOID,
		},
		// RFC 4525, 3: increment. RFC 3673, 2: "+". RFC 4529, 3: attributes of a
		// class. RFC 4526, 2: true and false filters. RFC 3866, 4: language tags and
		// language ranges.
		"supportedFeatures": {
			"1.3.6.1.1.14", "1.3.6.1.4.1.4203.1.5.1", "1.3.6.1.4.1.4203.1.5.2",
			"1.3.6.1.4.1.4203.1.5.3", "1.3.6.1.4.1.4203.1.5.4", "1.3.6.1.4.1.4203.1.5.5",
		},
	} {
		if !slices.Equal(dse.attributes[name], want) {
			t.Errorf("%s = %v, want %s", name, dse.attributes[name], want)
		}
	}

	// The directory itself stays hidden.
	entries, code = c.search(searchOptions{})
	testutil.Equal(t, "directory search", code, ldap.ResultNoSuchObject)
	testutil.Equal(t, "entries for an anonymous client", len(entries), 0)
}

// RFC 4512, 5.1: the attributes of the root DSE are operational and come only when
// the client asks for them. RFC 4511, 4.5.1.8: the names are those of the schema.
func TestRequestedAttributesOfRootDSE(t *testing.T) {
	c := connect(t, newDirectoryServer(t, nil))
	operational := []string{
		"namingContexts", "subschemaSubentry", "supportedControl", "supportedExtension", "supportedFeatures",
		"supportedLDAPVersion", "vendorName", "vendorVersion",
	}
	for name, tt := range map[string]struct {
		requested, want []string
	}{
		"no list":            {nil, []string{"objectClass"}},
		"all user":           {[]string{"*"}, []string{"objectClass"}},
		"all operational":    {[]string{"+"}, operational},
		"one in other case":  {[]string{"namingcontexts"}, []string{"namingContexts"}},
		"one by its OID":     {[]string{"1.3.6.1.4.1.1466.101.120.5"}, []string{"namingContexts"}},
		"user and one other": {[]string{"*", "vendorName"}, []string{"objectClass", "vendorName"}},
		"none":               {[]string{"1.1"}, nil},
		"unknown":            {[]string{"noSuchName"}, nil},
	} {
		for _, typesOnly := range []bool{false, true} {
			entries, code := c.search(searchOptions{rootDSE: true, attributes: tt.requested, typesOnly: typesOnly})
			testutil.Equal(t, name, code, ldap.ResultSuccess)
			testutil.Equal(t, "entries, "+name, len(entries), 1)
			if got := entries[""].names(); !slices.Equal(got, tt.want) {
				t.Errorf("%s: attributes = %v, want %v", name, got, tt.want)
			}
			for attribute, values := range entries[""].attributes {
				testutil.Equal(t, name+" has values of "+attribute, len(values) > 0, !typesOnly)
			}
		}
	}
}

// RFC 4511, 4.5.1.7: a filter that is not true gives no entry. The search itself
// is a success.
func TestFilterOnRootDSE(t *testing.T) {
	c := connect(t, newDirectoryServer(t, nil))
	for name, tt := range map[string]struct {
		options searchOptions
		want    int
	}{
		"its class":            {searchOptions{equal: [2]string{"objectClass", "TOP"}}, 1},
		"other class":          {searchOptions{equal: [2]string{"objectClass", "person"}}, 0},
		"its feature":          {searchOptions{equal: [2]string{"supportedFeatures", "1.3.6.1.4.1.4203.1.5.1"}}, 1},
		"unknown feature":      {searchOptions{equal: [2]string{"supportedFeatures", "1.2.3"}}, 0},
		"its attribute":        {searchOptions{filter: present("namingContexts")}, 1},
		"missing attribute":    {searchOptions{filter: present("altServer")}, 0},
		"unknown attribute":    {searchOptions{filter: present("noSuchName")}, 0},
		"not a class":          {searchOptions{filter: composed(ldap.FilterTagNot, present("objectClass"))}, 0},
		"not an unknown one":   {searchOptions{filter: composed(ldap.FilterTagNot, present("noSuchName"))}, 0},
		"true filter":          {searchOptions{filter: composed(ldap.FilterTagAnd)}, 1},
		"false filter":         {searchOptions{filter: composed(ldap.FilterTagOr)}, 0},
		"one part is not true": {searchOptions{filter: composed(ldap.FilterTagAnd, present("objectClass"), present("mail"))}, 0},
	} {
		tt.options.rootDSE = true
		entries, code := c.search(tt.options)
		testutil.Equal(t, name, code, ldap.ResultSuccess)
		testutil.Equal(t, "entries, "+name, len(entries), tt.want)
	}
}

// RFC 4512, 5.1: a search below the root does not find the root DSE. RFC 4511,
// 4.5.1.2: one level holds only the entries directly below the root, and the
// entry dc=example,dc=com is two levels below it.
func TestSearchBelowRoot(t *testing.T) {
	c := connectAs(t, newDirectoryServer(t, nil), rootDN, rootPW)
	for _, options := range []searchOptions{{}, {equal: [2]string{"objectClass", "inetOrgPerson"}}} {
		options.belowRoot = ldap.ScopeSingleLevel
		entries, code := c.search(options)
		testutil.Equal(t, "one level", code, ldap.ResultSuccess)
		testutil.Equal(t, "entries of one level", len(entries), 0)
	}
	entries, code := c.search(searchOptions{belowRoot: ldap.ScopeWholeSubtree})
	testutil.Equal(t, "whole tree", code, ldap.ResultSuccess)
	if _, found := entries[""]; found || entries[aliceDN].dn != aliceDN || entries["dc=example,dc=com"].dn == "" {
		t.Errorf("entries of the whole tree = %v, want all but the root DSE", entries)
	}
}
