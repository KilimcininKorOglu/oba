package main

import (
	"strings"
	"testing"

	"github.com/KilimcininKorOglu/oba/internal/ldap"
	"github.com/KilimcininKorOglu/oba/internal/testutil"
)

// A client that sends an entry over the limit gets a refusal that names the
// limit, and the server goes on. A long value is no reason for a refusal.
func TestEntryOverTheLimitIsRefused(t *testing.T) {
	srv := newDirectoryServer(t, exampleRules())
	before := len(entriesOf(t, srv))
	root := connectAs(t, srv, rootDN, rootPW)

	longDN := "uid=" + strings.Repeat("a", 5000) + ",ou=users,dc=example,dc=com"
	testutil.Equal(t, "add", root.add(longDN, userAttributes("a")), ldap.ResultAdminLimitExceeded)
	testutil.Equal(t, "entries", len(entriesOf(t, srv)), before)

	longName := strings.Repeat("n", 5000)
	testutil.Equal(t, "long cn", root.replace(bobDN, "cn", longName), ldap.ResultSuccess)
	names := entriesOf(t, srv)[bobDN].attributes["cn"]
	if len(names) != 1 || names[0] != longName {
		t.Errorf("the long cn is not stored completely: %d values", len(names))
	}
}
