package rest

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/KilimcininKorOglu/oba/internal/backend"
	"github.com/KilimcininKorOglu/oba/internal/logging"
	"github.com/KilimcininKorOglu/oba/internal/testutil"
)

// A success status with a cut off body would tell the client that it has the
// whole answer.
func TestUnencodableResponseIsServerError(t *testing.T) {
	rec := httptest.NewRecorder()
	writeJSON(rec, http.StatusOK, map[string]any{"value": func() {}})

	if rec.Code != http.StatusInternalServerError {
		t.Errorf("status = %d, want 500", rec.Code)
	}
	var body ErrorResponse
	if err := json.Unmarshal(rec.Body.Bytes(), &body); err != nil {
		t.Fatalf("body %q is no JSON error: %v", rec.Body.String(), err)
	}
	if body.Code != http.StatusInternalServerError || body.Error == "" {
		t.Errorf("body = %+v, want an error with code 500", body)
	}
}

// RFC 9110, 15.5.9: 408 blames a client that sent its request too slowly, and some
// clients then send it again by themselves. A slow search is no such case.
func TestSlowSearchDoesNotBlameTheClient(t *testing.T) {
	status, code, _ := mapBackendError(backend.ErrTimeLimitExceeded)
	testutil.Equal(t, "status", status, http.StatusGatewayTimeout)
	testutil.Equal(t, "error", code, "time_limit_exceeded")
}

// docs/REST_API.md describes the endpoint as a stream, so each line must leave
// the server at once, also behind the logging middleware.
func TestStreamSearchFlushesThroughMiddleware(t *testing.T) {
	h := newCookieTestHandlers(t)
	handler := LoggingMiddleware(logging.NewNop())(http.HandlerFunc(h.HandleStreamSearch))

	rec := httptest.NewRecorder()
	handler.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/api/v1/search/stream?baseDN=dc%3Dexample%2Cdc%3Dcom", nil))

	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200", rec.Code)
	}
	if !rec.Flushed {
		t.Error("the response was not flushed")
	}
	var last struct {
		Done  bool `json:"done"`
		Count int  `json:"count"`
	}
	lines := bytes.Split(bytes.TrimSpace(rec.Body.Bytes()), []byte("\n"))
	if err := json.Unmarshal(lines[len(lines)-1], &last); err != nil {
		t.Fatalf("last line %q: %v", lines[len(lines)-1], err)
	}
	if entries := len(lines) - 1; !last.Done || last.Count != entries {
		t.Errorf("last line = %+v, want done with count %d", last, entries)
	}
}
