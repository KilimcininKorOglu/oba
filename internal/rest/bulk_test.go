package rest

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"

	"github.com/KilimcininKorOglu/oba/internal/backend"
	"github.com/KilimcininKorOglu/oba/internal/testutil"
)

const bulkTestDN = "uid=alice,ou=users,dc=example,dc=com"

func addTestEntry(t *testing.T, h *Handlers, dn string, attributes map[string][]string) {
	t.Helper()
	testutil.NoError(t, h.backend.As(cookieTestRootDN).Add(&backend.Entry{DN: dn, Attributes: attributes}))
}

// asRoot gives the request the user that the auth middleware sets for a login of
// the root account.
func asRoot(r *http.Request) *http.Request {
	return r.WithContext(context.WithValue(r.Context(), bindDNKey{}, cookieTestRootDN))
}

// newBulkTestHandlers returns handlers over a directory with one user.
func newBulkTestHandlers(t *testing.T) *Handlers {
	t.Helper()
	h := newCookieTestHandlers(t)
	addTestEntry(t, h, "dc=example,dc=com", map[string][]string{"objectclass": {"domain"}, "dc": {"example"}})
	addTestEntry(t, h, "ou=users,dc=example,dc=com", map[string][]string{"objectclass": {"organizationalUnit"}, "ou": {"users"}})
	addTestEntry(t, h, bulkTestDN, map[string][]string{
		"objectclass": {"inetOrgPerson"}, "uid": {"alice"}, "cn": {"Alice"}, "sn": {"Smith"},
	})
	return h
}

func postBulk(t *testing.T, h *Handlers, body string) (int, BulkResponse) {
	t.Helper()
	rec := httptest.NewRecorder()
	h.HandleBulk(rec, asRoot(httptest.NewRequest(http.MethodPost, "/api/v1/bulk", strings.NewReader(body))))
	var response BulkResponse
	testutil.NoError(t, json.Unmarshal(rec.Body.Bytes(), &response))
	return rec.Code, response
}

func storedValues(t *testing.T, h *Handlers, dn, attribute string) []string {
	t.Helper()
	return testutil.Must(h.backend.As(cookieTestRootDN).Get(dn))(t).GetAttribute(attribute)
}

// docs/REST_API.md names add, delete and replace. Another operation must not
// change the entry.
func TestBulkRefusesUnknownChange(t *testing.T) {
	h := newBulkTestHandlers(t)
	status, response := postBulk(t, h, `{"operations":[{"operation":"modify","dn":"`+bulkTestDN+`",
		"changes":[{"operation":"remove","attribute":"cn","values":["Mallory"]}]}]}`)

	testutil.Equal(t, "status", status, http.StatusBadRequest)
	testutil.Equal(t, "failed operations", response.Failed, 1)
	if got := storedValues(t, h, bulkTestDN, "cn"); !slices.Equal(got, []string{"Alice"}) {
		t.Errorf("cn = %v, want the old value", got)
	}
}

func TestBulkStopOnError(t *testing.T) {
	h := newBulkTestHandlers(t)
	status, response := postBulk(t, h, `{"stopOnError":true,"operations":[
		{"operation":"modify","dn":"`+bulkTestDN+`","changes":[{"operation":"replace","attribute":"sn","values":["Jones"]}]},
		{"operation":"delete","dn":"uid=nobody,ou=users,dc=example,dc=com"},
		{"operation":"delete","dn":"`+bulkTestDN+`"}]}`)

	testutil.Equal(t, "status", status, http.StatusMultiStatus)
	testutil.Equal(t, "succeeded", response.Succeeded, 1)
	testutil.Equal(t, "failed", response.Failed, 1)
	testutil.Equal(t, "results", len(response.Results), 3)
	skipped := response.Results[2]
	testutil.Equal(t, "skipped operation", skipped, BulkOperationResult{
		Index: 2, DN: bulkTestDN, Operation: "delete", Error: "skipped due to previous error",
	})
	if got := storedValues(t, h, bulkTestDN, "sn"); !slices.Equal(got, []string{"Jones"}) {
		t.Errorf("sn = %v, want the value of the first operation and an entry that still exists", got)
	}
}
