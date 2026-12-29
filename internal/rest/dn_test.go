package rest

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/url"
	"slices"
	"strings"
	"testing"

	"github.com/KilimcininKorOglu/oba/internal/testutil"
)

// RFC 4514: every spelling names the same entry, and the answer has the written one.
func TestEverySpellingOverREST(t *testing.T) {
	const written, other = `CN=Lab\, North,ou=users,dc=example,dc=com`, `commonName=lab\2c north, OU=Users,dc=example,dc=com`
	const moved = `CN=Lab\, South,ou=users,dc=example,dc=com`
	s := newAccessTestServer(t)
	root := requestsOf(t, s, cookieTestRootDN)
	create := func(path string, body map[string]any) (int, string) {
		t.Helper()
		r := httptest.NewRequest(http.MethodPost, path, strings.NewReader(string(testutil.Must(json.Marshal(body))(t))))
		r.Header.Set("Authorization", "Bearer "+root.token)
		rec := httptest.NewRecorder()
		s.router.ServeHTTP(rec, r)
		return rec.Code, rec.Header().Get("Location")
	}
	device := func(dn string) map[string]any {
		return map[string]any{"dn": dn, "attributes": map[string][]string{"objectClass": {"device"}}}
	}
	shownDN := func(dn string) string {
		t.Helper()
		status, body := root.send(http.MethodGet, entryPath(dn), "")
		testutil.Equal(t, "status for "+dn, status, http.StatusOK)
		var entry struct{ DN string }
		testutil.NoError(t, json.Unmarshal([]byte(body), &entry))
		return entry.DN
	}

	status, location := create("/api/v1/entries", device(written))
	testutil.Equal(t, "add", status, http.StatusCreated)
	testutil.Equal(t, "address", location, "/api/v1/entries/"+url.PathEscape(written))
	testutil.Equal(t, "DN", shownDN(other), written)
	status, _ = create("/api/v1/entries", device(other))
	testutil.Equal(t, "add again", status, http.StatusConflict)
	status, _ = create("/api/v1/entries", device("cn=d1,,ou=users,dc=example,dc=com"))
	testutil.Equal(t, "add with an empty level", status, http.StatusBadRequest)
	testutil.Equal(t, "DN after the refused adds", shownDN(other), written)

	_, location = create(entryPath(other)+"/move", map[string]any{"newRDN": `CN=Lab\, South`, "deleteOldRDN": true})
	testutil.Equal(t, "address after the move", location, "/api/v1/entries/"+url.PathEscape(moved))
	testutil.Equal(t, "DN after the move", shownDN(`cn=lab\, south,ou=users,dc=example,dc=com`), moved)
	status, _ = root.send(http.MethodDelete, entryPath(`cn=lab\2C south,ou=users,dc=example,dc=com`), "")
	testutil.Equal(t, "delete", status, http.StatusNoContent)
}

// The list of children names a level that the user may not read, when the user
// may read an entry below it. A comma in a value is no new level.
func TestChildrenOfNamesWithCommas(t *testing.T) {
	h := newCookieTestHandlers(t)
	const unit = `ou=R\, D,dc=example,dc=com`
	addTestEntry(t, h, unit, map[string][]string{"objectClass": {"organizationalUnit"}})
	addTestEntry(t, h, `cn=One\, Two,OU=r\2C d,dc=example,dc=com`, map[string][]string{"objectClass": {"device"}})
	for base, want := range map[string]string{"DC=Example, dc=com": unit, `ou=r\2cd,dc=example,dc=com`: "", unit: `cn=One\, Two,` + unit} {
		dns, _ := searchDNs(t, h, url.Values{"baseDN": {base}, "scope": {"one"}})
		if want == "" {
			testutil.Equal(t, "children of another name", len(dns), 0)
		} else if !slices.Contains(dns, want) {
			t.Errorf("children of %s = %q, want %s", base, dns, want)
		}
	}
}
