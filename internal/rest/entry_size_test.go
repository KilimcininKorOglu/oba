package rest

import (
	"encoding/json"
	"net/http"
	"strings"
	"testing"

	"github.com/KilimcininKorOglu/oba/internal/testutil"
)

// The sender must learn that the entry is too large. Status 500 would blame the
// server.
func TestTooLongDNIsAnErrorOfTheSender(t *testing.T) {
	s := newAccessTestServer(t)
	dn := "uid=" + strings.Repeat("a", 5000) + ",ou=users,dc=example,dc=com"
	status, body := requestsOf(t, s, cookieTestRootDN).send(http.MethodPost, "/api/v1/entries",
		`{"dn":"`+dn+`","attributes":{"objectClass":["inetOrgPerson"],"uid":["a"],"cn":["A"],"sn":["A"]}}`)
	testutil.Equal(t, "status", status, http.StatusRequestEntityTooLarge)
	var answer ErrorResponse
	testutil.NoError(t, json.Unmarshal([]byte(body), &answer))
	testutil.Equal(t, "error", answer.Error, "entry_too_large")

	root := s.handlers.backend.As(cookieTestRootDN)
	if _, err := root.Get(dn); err == nil {
		t.Error("the refused entry is stored")
	}
	testutil.Must(root.Get(accessTestBob))(t)
}
