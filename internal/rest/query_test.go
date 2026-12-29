package rest

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/url"
	"slices"
	"testing"

	"github.com/KilimcininKorOglu/oba/internal/logging"
	"github.com/KilimcininKorOglu/oba/internal/testutil"
)

func get(handler http.HandlerFunc, path string, query url.Values) *httptest.ResponseRecorder {
	rec := httptest.NewRecorder()
	handler(rec, asRoot(httptest.NewRequest(http.MethodGet, path+"?"+query.Encode(), nil)))
	return rec
}

// newLogTestHandlers returns handlers with an enabled log store.
func newLogTestHandlers(t *testing.T) *Handlers {
	t.Helper()
	h := newBulkTestHandlers(t)
	logger := logging.New(logging.Config{Level: "error", Format: "json", Output: "stderr"})
	store := testutil.Must(logging.NewLogStore(logging.LogStoreConfig{Enabled: true, DBPath: t.TempDir(), MaxEntries: 100}))(t)
	t.Cleanup(func() { testutil.Close(t, store) })
	logger.SetStore(store)
	h.SetLogger(logger)
	return h
}

// A wrong value must not fall back to the default: a client that asks for 1o
// entries would get all of them, and a wrong time would export every log.
func TestWrongQueryValuesAreRefused(t *testing.T) {
	h := newLogTestHandlers(t)
	tests := []struct {
		name    string
		handler http.HandlerFunc
		key     string
		value   string
	}{
		{"search offset", h.HandleSearch, "offset", "ten"},
		{"search negative offset", h.HandleSearch, "offset", "-1"},
		{"search limit", h.HandleSearch, "limit", "1o"},
		{"search negative limit", h.HandleSearch, "limit", "-5"},
		{"search time limit", h.HandleSearch, "timeLimit", "5s"},
		{"search time limit over the range", h.HandleSearch, "timeLimit", "99999999999999999999"},
		{"search scope", h.HandleSearch, "scope", "all"},
		{"stream scope", h.HandleStreamSearch, "scope", "all"},
		{"search filter", h.HandleSearch, "filter", "(cn=a"},
		{"stream filter", h.HandleStreamSearch, "filter", "(cn=a"},
		{"log offset", h.HandleGetLogs, "offset", "-1"},
		{"log limit", h.HandleGetLogs, "limit", "x"},
		{"log start time", h.HandleGetLogs, "start_time", "yesterday"},
		{"log end time", h.HandleGetLogs, "end_time", "2026-13-01"},
		{"export start time", h.HandleExportLogs, "start_time", "yesterday"},
		{"export end time", h.HandleExportLogs, "end_time", "tomorrow"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			rec := get(tt.handler, "/", url.Values{"baseDN": {"dc=example,dc=com"}, tt.key: {tt.value}})
			testutil.Equal(t, "status", rec.Code, http.StatusBadRequest)
			var body ErrorResponse
			testutil.NoError(t, json.Unmarshal(rec.Body.Bytes(), &body))
			testutil.Equal(t, "code", body.Code, http.StatusBadRequest)
		})
	}
}

func searchDNs(t *testing.T, h *Handlers, query url.Values) ([]string, SearchResponse) {
	t.Helper()
	rec := get(h.HandleSearch, "/api/v1/search", query)
	testutil.Equal(t, "status", rec.Code, http.StatusOK)
	var response SearchResponse
	testutil.NoError(t, json.Unmarshal(rec.Body.Bytes(), &response))
	dns := make([]string, 0, len(response.Entries))
	for _, entry := range response.Entries {
		dns = append(dns, entry.DN)
	}
	slices.Sort(dns)
	return dns, response
}

func TestSearchPages(t *testing.T) {
	h := newBulkTestHandlers(t)
	base := "dc=example,dc=com"
	tests := []struct {
		name          string
		offset, limit string
		entries       int
		hasMore       bool
	}{
		{"all", "", "", 4, false},
		{"first page", "0", "2", 2, true},
		{"last page", "3", "2", 1, false},
		{"exact end", "2", "2", 2, false},
		{"after the end", "4", "2", 0, false},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			dns, response := searchDNs(t, h, url.Values{"baseDN": {base}, "offset": {tt.offset}, "limit": {tt.limit}})
			testutil.Equal(t, "entries", len(dns), tt.entries)
			testutil.Equal(t, "totalCount", response.TotalCount, 4)
			testutil.Equal(t, "hasMore", response.HasMore, tt.hasMore)
		})
	}
}

func TestSearchReturnsRequestedAttributes(t *testing.T) {
	h := newBulkTestHandlers(t)
	_, response := searchDNs(t, h, url.Values{"baseDN": {bulkTestDN}, "scope": {"base"}, "attributes": {"CN, sn"}})
	testutil.Equal(t, "entries", len(response.Entries), 1)
	attributes := response.Entries[0].Attributes
	testutil.Equal(t, "attributes", len(attributes), 2)
	if !slices.Equal(attributes["cn"], []string{"Alice"}) || !slices.Equal(attributes["sn"], []string{"Smith"}) {
		t.Errorf("attributes = %v, want cn and sn", attributes)
	}

	// docs/ldap-design.md: REST returns the names of the schema, and the
	// operational attributes only with "+" or without a list.
	for list, want := range map[string]map[string]bool{
		"":             {"objectClass": true, "entryUUID": true, "objectclass": false},
		"*":            {"objectClass": true, "entryUUID": false},
		"2.5.4.3":      {"cn": true, "2.5.4.3": false, "sn": false},
		"name":         {"cn": true, "sn": true, "objectClass": false},
		"userPassword": {"userPassword": false},
	} {
		_, response := searchDNs(t, h, url.Values{"baseDN": {bulkTestDN}, "scope": {"base"}, "attributes": {list}})
		testutil.Equal(t, "entries", len(response.Entries), 1)
		for name, returned := range want {
			testutil.Equal(t, list+" returns "+name, response.Entries[0].Attributes[name] != nil, returned)
		}
	}
}

// docs/REST_API.md: base is only the base entry, one is its direct children.
// A filter must not widen the scope.
func TestSearchScopeWithFilter(t *testing.T) {
	h := newBulkTestHandlers(t)
	tests := []struct {
		scope string
		want  []string
	}{
		{"base", []string{"dc=example,dc=com"}},
		{"one", []string{"ou=groups,dc=example,dc=com", "ou=users,dc=example,dc=com"}},
		{"sub", []string{"dc=example,dc=com", "ou=groups,dc=example,dc=com", "ou=users,dc=example,dc=com", bulkTestDN}},
	}
	for _, tt := range tests {
		t.Run(tt.scope, func(t *testing.T) {
			dns, _ := searchDNs(t, h, url.Values{
				"baseDN": {"dc=example,dc=com"}, "scope": {tt.scope}, "filter": {"(objectClass=*)"},
			})
			if !slices.Equal(dns, tt.want) {
				t.Errorf("DNs = %v, want %v", dns, tt.want)
			}
		})
	}
}
