// Package tests provides compatibility tests for the Oba LDAP server.
// These tests verify compatibility with common LDAP clients and tools.
package tests

import (
	"net"
	"slices"
	"sync"
	"testing"

	"github.com/KilimcininKorOglu/oba/internal/backend"
	"github.com/KilimcininKorOglu/oba/internal/ldap"
	"github.com/KilimcininKorOglu/oba/internal/testutil"
	"github.com/KilimcininKorOglu/oba/internal/testutil/bertest"
)

const (
	aliceDN   = "uid=alice,ou=users,dc=test,dc=com"
	bobDN     = "uid=bob,ou=users,dc=test,dc=com"
	charlieDN = "uid=charlie,ou=users,dc=test,dc=com"
	spacedDN  = "cn=test user,ou=users,dc=test,dc=com"
	adminsDN  = "cn=admins,ou=groups,dc=test,dc=com"
)

// TestClientCompatibility tests compatibility with various LDAP clients.
func TestClientCompatibility(t *testing.T) {
	if testing.Short() {
		t.Skip("skipping compatibility test in short mode")
	}

	srv := testutil.Must(NewTestServer(nil))(t)
	testutil.NoError(t, srv.Start())
	defer testutil.Run(t, srv.Stop)
	setupCompatTestData(t, srv)

	for name, test := range map[string]func(*testing.T, *TestServer){
		"protocol_compliance":   testProtocolCompliance,
		"filter_types":          testFilterTypes,
		"substring_filters":     testSubstringFilters,
		"search_scopes":         testSearchScopes,
		"error_codes":           testErrorCodes,
		"attribute_handling":    testAttributeHandling,
		"dn_handling":           testDNHandling,
		"concurrent_operations": testConcurrentOperations,
	} {
		t.Run(name, func(t *testing.T) { test(t, srv) })
	}
}

// addTestEntry adds an entry. The attributes are pairs of a name and a value,
// and a name may repeat.
func addTestEntry(t *testing.T, srv *TestServer, dn string, objectClasses []string, attributes ...string) {
	t.Helper()
	values := map[string][]string{"objectclass": objectClasses}
	for pair := range slices.Chunk(attributes, 2) {
		values[pair[0]] = append(values[pair[0]], pair[1])
	}
	entry := backend.NewEntry(dn)
	for name, list := range values {
		entry.SetAttribute(name, list...)
	}
	testutil.NoError(t, srv.Backend().Add(entry))
}

// setupCompatTestData adds test entries for compatibility tests. The server
// creates the base entry and the OUs itself.
func setupCompatTestData(t *testing.T, srv *TestServer) {
	t.Helper()
	person := []string{"inetOrgPerson", "person", "top"}
	addTestEntry(t, srv, aliceDN, person, "uid", "alice", "cn", "Alice Smith", "sn", "Smith",
		"mail", "alice@test.com", "description", "Test user Alice", "telephoneNumber", "+1-555-0101")
	addTestEntry(t, srv, bobDN, person, "uid", "bob", "cn", "Bob Jones", "sn", "Jones",
		"mail", "bob@test.com", "description", "Test user Bob")
	addTestEntry(t, srv, charlieDN, person, "uid", "charlie", "cn", "Charlie Admin Brown", "sn", "Brown",
		"mail", "charlie@test.com", "description", "Admin user Charlie")
	addTestEntry(t, srv, spacedDN, person, "cn", "Test User", "sn", "User")
	addTestEntry(t, srv, adminsDN, []string{"groupOfNames", "top"}, "cn", "admins", "member", aliceDN, "member", charlieDN)
}

// dialTestServer opens a connection that the end of the test closes.
func dialTestServer(t *testing.T, srv *TestServer) net.Conn {
	t.Helper()
	conn := testutil.Must(net.Dial("tcp", srv.Address()))(t)
	t.Cleanup(func() { testutil.Close(t, conn) })
	return conn
}

// dialAsRoot opens a connection and binds as the root user.
func dialAsRoot(t *testing.T, srv *TestServer) net.Conn {
	t.Helper()
	conn := dialTestServer(t, srv)
	testutil.NoError(t, performBind(conn, srv.Config().RootDN, srv.Config().RootPassword))
	return conn
}

// exchange sends a request and returns the response.
func exchange(t *testing.T, conn net.Conn, req *ldap.LDAPMessage) *ldap.LDAPMessage {
	t.Helper()
	testutil.NoError(t, sendMessage(conn, req))
	return testutil.Must(readMessage(conn))(t)
}

// searchAsRoot sends a search request as the root user and checks the result
// code.
func searchAsRoot(t *testing.T, srv *TestServer, req *ldap.LDAPMessage, want ldap.ResultCode) []*SearchResultEntry {
	t.Helper()
	conn := dialAsRoot(t, srv)
	testutil.NoError(t, sendMessage(conn, req))
	entries, code, err := readSearchResults(conn)
	testutil.NoError(t, err)
	testutil.Equal(t, "result code", code, want)
	return entries
}

// checkDNs compares the DNs of the entries. The order is not defined.
func checkDNs(t *testing.T, entries []*SearchResultEntry, want ...string) {
	t.Helper()
	got := make([]string, 0, len(entries))
	for _, entry := range entries {
		got = append(got, entry.DN)
	}
	slices.Sort(got)
	slices.Sort(want)
	if !slices.Equal(got, want) {
		t.Errorf("DNs = %v, want %v", got, want)
	}
}

// testProtocolCompliance tests basic LDAP protocol compliance.
func testProtocolCompliance(t *testing.T, srv *TestServer) {
	tests := []struct {
		name         string
		messageID    int
		version      int
		dn, password string
		want         ldap.ResultCode
	}{
		{"ldap_v3_bind", 1, 3, srv.Config().RootDN, srv.Config().RootPassword, ldap.ResultSuccess},
		{"anonymous_bind", 1, 3, "", "", ldap.ResultSuccess},
		{"message_id_tracking", 42, 3, "", "", ldap.ResultSuccess},
		{"invalid_credentials", 1, 3, srv.Config().RootDN, "wrongpassword", ldap.ResultInvalidCredentials},
		{"protocol_error_ldap_v2", 1, 2, "", "", ldap.ResultProtocolError},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			resp := exchange(t, dialTestServer(t, srv), createBindRequest(tt.messageID, tt.version, tt.dn, tt.password))
			testutil.Equal(t, "result code", parseBindResponse(resp), tt.want)
			testutil.Equal(t, "message ID", resp.MessageID, tt.messageID)
		})
	}
}

// testFilterTypes tests various LDAP filter types.
func testFilterTypes(t *testing.T, srv *TestServer) {
	tests := []struct {
		name   string
		filter string
		want   []string
	}{
		{"equality_filter", "(uid=alice)", []string{aliceDN}},
		{"presence_filter", "(mail=*)", []string{aliceDN, bobDN, charlieDN}},
		{"objectclass_filter", "(objectclass=groupOfNames)", []string{adminsDN}},
		{"no_match_filter", "(uid=nonexistent)", nil},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			req := createSearchRequest(2, "dc=test,dc=com", ldap.ScopeWholeSubtree, tt.filter, nil)
			checkDNs(t, searchAsRoot(t, srv, req, ldap.ResultSuccess), tt.want...)
		})
	}
}

// testSubstringFilters tests substring filter types with proper encoding.
func testSubstringFilters(t *testing.T, srv *TestServer) {
	tests := []struct {
		name string
		attr string
		tag  int
		text string
		want string
	}{
		{"prefix_filter", "cn", ldap.SubstringInitial, "Alice", aliceDN},
		{"suffix_filter", "cn", ldap.SubstringFinal, "Jones", bobDN},
		{"contains_filter", "description", ldap.SubstringAny, "Admin", charlieDN},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			filter := bertest.NewEncoder(128)
			filter.WriteOctetString([]byte(tt.attr))
			pos := filter.BeginSequence()
			filter.WriteTaggedValue(tt.tag, false, []byte(tt.text))
			filter.EndSequence(pos)

			req := encodeSearchRequest(2, "dc=test,dc=com", ldap.ScopeWholeSubtree, nil, func(e *bertest.Encoder) {
				e.WriteTaggedValue(ldap.FilterTagSubstrings, true, filter.Bytes())
			})
			checkDNs(t, searchAsRoot(t, srv, req, ldap.ResultSuccess), tt.want)
		})
	}
}

// testSearchScopes tests different search scopes.
func testSearchScopes(t *testing.T, srv *TestServer) {
	users, groups := "ou=users,dc=test,dc=com", "ou=groups,dc=test,dc=com"
	tests := []struct {
		name  string
		base  string
		scope ldap.SearchScope
		want  []string
	}{
		{"base_scope", aliceDN, ldap.ScopeBaseObject, []string{aliceDN}},
		{"onelevel_scope", users, ldap.ScopeSingleLevel, []string{aliceDN, bobDN, charlieDN, spacedDN}},
		{"subtree_scope", groups, ldap.ScopeWholeSubtree, []string{groups, adminsDN}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			req := createSearchRequest(2, tt.base, tt.scope, "(objectclass=*)", nil)
			checkDNs(t, searchAsRoot(t, srv, req, ldap.ResultSuccess), tt.want...)
		})
	}
}

// testErrorCodes tests that correct LDAP error codes are returned.
func testErrorCodes(t *testing.T, srv *TestServer) {
	t.Run("no_such_object", func(t *testing.T) {
		req := createSearchRequest(2, "ou=nonexistent,dc=test,dc=com", ldap.ScopeBaseObject, "(objectclass=*)", nil)
		checkDNs(t, searchAsRoot(t, srv, req, ldap.ResultNoSuchObject))
	})

	t.Run("entry_already_exists", func(t *testing.T) {
		req := createAddRequest(2, aliceDN, []ldap.Attribute{
			{Type: "objectclass", Values: [][]byte{[]byte("inetOrgPerson"), []byte("person"), []byte("top")}},
			{Type: "uid", Values: [][]byte{[]byte("alice")}},
			{Type: "cn", Values: [][]byte{[]byte("Alice Duplicate")}},
			{Type: "sn", Values: [][]byte{[]byte("Duplicate")}},
		})
		resp := exchange(t, dialAsRoot(t, srv), req)
		testutil.Equal(t, "result code", parseAddResponse(resp), ldap.ResultEntryAlreadyExists)
		checkAttributes(t, srv, aliceDN, map[string][]string{"cn": {"Alice Smith"}})
	})
}

// checkAttributes requests the wanted attributes of an entry. The answer must
// hold these attributes and no other one.
func checkAttributes(t *testing.T, srv *TestServer, dn string, want map[string][]string) {
	t.Helper()
	names := make([]string, 0, len(want))
	for name := range want {
		names = append(names, name)
	}
	entries := searchAsRoot(t, srv, createSearchRequest(2, dn, ldap.ScopeBaseObject, "(objectclass=*)", names), ldap.ResultSuccess)
	if len(entries) != 1 {
		t.Fatalf("got %d entries, want 1", len(entries))
	}
	testutil.Equal(t, "attributes", len(entries[0].Attributes), len(want))
	for _, attr := range entries[0].Attributes {
		var values []string
		for _, value := range attr.Values {
			values = append(values, string(value))
		}
		if !slices.Equal(values, want[attr.Type]) {
			t.Errorf("%s = %v, want %v", attr.Type, values, want[attr.Type])
		}
	}
}

// testAttributeHandling tests attribute handling compatibility.
func testAttributeHandling(t *testing.T, srv *TestServer) {
	t.Run("attribute_selection", func(t *testing.T) {
		checkAttributes(t, srv, aliceDN, map[string][]string{"cn": {"Alice Smith"}, "mail": {"alice@test.com"}})
	})
	t.Run("multi_value_attributes", func(t *testing.T) {
		checkAttributes(t, srv, adminsDN, map[string][]string{"member": {aliceDN, charlieDN}})
	})
}

// testDNHandling tests DN handling compatibility.
func testDNHandling(t *testing.T, srv *TestServer) {
	for name, dn := range map[string]string{
		"case_insensitive_dn": "UID=ALICE,OU=USERS,DC=TEST,DC=COM",
		"dn_with_spaces":      spacedDN,
	} {
		t.Run(name, func(t *testing.T) {
			req := createSearchRequest(2, dn, ldap.ScopeBaseObject, "(objectclass=*)", nil)
			testutil.Equal(t, "entries", len(searchAsRoot(t, srv, req, ldap.ResultSuccess)), 1)
		})
	}
}

// testConcurrentOperations tests concurrent LDAP operations.
func testConcurrentOperations(t *testing.T, srv *TestServer) {
	var wg sync.WaitGroup
	for range 10 {
		wg.Go(func() {
			if err := searchRepeatedly(srv, 5); err != nil {
				t.Errorf("concurrent search failed: %v", err)
			}
		})
	}
	wg.Wait()
}

// searchRepeatedly binds and sends searches on one connection.
func searchRepeatedly(srv *TestServer, count int) (err error) {
	conn, err := net.Dial("tcp", srv.Address())
	if err != nil {
		return err
	}
	defer func() {
		if closeErr := conn.Close(); err == nil {
			err = closeErr
		}
	}()
	if err := performBind(conn, srv.Config().RootDN, srv.Config().RootPassword); err != nil {
		return err
	}
	for i := range count {
		if err := sendMessage(conn, createSearchRequest(i+2, "dc=test,dc=com", ldap.ScopeWholeSubtree, "(objectclass=*)", nil)); err != nil {
			return err
		}
		_, code, err := readSearchResults(conn)
		if err != nil {
			return err
		}
		if code != ldap.ResultSuccess {
			return &ldapError{code: code, message: "search failed"}
		}
	}
	return nil
}
