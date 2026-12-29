package rest

import (
	"encoding/json"
	"net/http"
	"slices"
	"testing"

	"github.com/KilimcininKorOglu/oba/internal/testutil"
)

// docs/ldap-design.md: a user reads the schema without a rule, and nobody changes
// it.
func TestSchemaEntryOverREST(t *testing.T) {
	s := newAccessTestServer(t)
	path := entryPath("CN=Subschema")
	read := func(a *accessTest) Entry {
		t.Helper()
		status, body := a.send(http.MethodGet, path, "")
		testutil.Equal(t, "status", status, http.StatusOK)
		var entry Entry
		testutil.NoError(t, json.Unmarshal([]byte(body), &entry))
		return entry
	}
	before := read(requestsOf(t, s, bulkTestDN))
	testutil.Equal(t, "DN", before.DN, "cn=subschema")

	root := requestsOf(t, s, cookieTestRootDN)
	for _, tt := range []struct{ name, method, path, body string }{
		{"add", http.MethodPost, "/api/v1/entries", `{"dn":"cn=subschema","attributes":{"objectClass":["device"],"cn":["subschema"]}}`},
		{"change", http.MethodPatch, path, replaceBody("cn", "other")},
		{"delete", http.MethodDelete, path, ""},
		{"move", http.MethodPost, path + "/move", `{"newRDN":"cn=other","deleteOldRDN":true}`},
	} {
		status, body := root.send(tt.method, tt.path, tt.body)
		testutil.Equal(t, tt.name+": status", status, http.StatusForbidden)
		var answer ErrorResponse
		testutil.NoError(t, json.Unmarshal([]byte(body), &answer))
		testutil.Equal(t, tt.name+": error", answer.Error, "read_only_entry")
	}
	after := read(root)
	for name, values := range before.Attributes {
		if !slices.Equal(values, after.Attributes[name]) {
			t.Errorf("%s changed", name)
		}
	}
}
