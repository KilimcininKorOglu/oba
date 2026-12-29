package rest

import (
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"

	"github.com/KilimcininKorOglu/oba/internal/testutil"
)

// RFC 8259: 2 (one value), 4 (unique names), 8.1 (UTF-8) and 8.2 (half of a
// surrogate pair). A body that breaks a rule must not be stored in another form.
func TestBrokenBodiesAreRefused(t *testing.T) {
	s := newAccessTestServer(t)
	root := requestsOf(t, s, cookieTestRootDN)
	const device = `"objectClass":["device"]`
	entry := func(dn, attributes string) string {
		return `{"dn":"` + dn + `","attributes":{` + device + attributes + `}}`
	}
	for name, body := range map[string]string{
		"data after the value":    entry("cn=x,dc=example,dc=com", `,"cn":["x"]`) + "x",
		"second value":            entry("cn=x,dc=example,dc=com", `,"cn":["x"]`) + "{}",
		"attribute given twice":   entry("cn=x,dc=example,dc=com", `,"cn":["x"],"cn":["y"]`),
		"half pair in a value":    entry("cn=x,dc=example,dc=com", `,"cn":["x"],"description":["\ud800"]`),
		"half pair in the DN":     entry(`cn=\ud800,dc=example,dc=com`, ""),
		"other bytes in the DN":   entry("cn=\xFF,dc=example,dc=com", ""),
		"other bytes in a name":   entry("cn=x,dc=example,dc=com", `,"cn":["x"],"`+"\xFF"+`":["x"]`),
		"other bytes in a value":  entry("cn=x,dc=example,dc=com", `,"cn":["x"],"description":["`+"\xFF"+`"]`),
		"body that ends too soon": entry("cn=x,dc=example,dc=com", "")[:20],
		"no body":                 "",
	} {
		status, answer := root.send(http.MethodPost, "/api/v1/entries", body)
		if status != http.StatusBadRequest || !strings.Contains(answer, `"invalid_request"`) {
			t.Errorf("%s = %d %s, want 400 invalid_request", name, status, answer)
		}
	}
	dns, _ := searchDNs(t, s.handlers, map[string][]string{"baseDN": {"dc=example,dc=com"}, "filter": {"(objectClass=device)"}})
	if len(dns) != 0 {
		t.Errorf("entries of refused requests = %v", dns)
	}

	// A whole pair is one character.
	status, _ := root.send(http.MethodPatch, entryPath(accessTestBob), replaceBody("description", `\ud83d\ude00`)+"\n")
	testutil.Equal(t, "status of a whole pair", status, http.StatusOK)
	if got := storedValues(t, s.handlers, accessTestBob, "description"); !slices.Equal(got, []string{"😀"}) {
		t.Errorf("description = %q, want the character", got)
	}
}

// hugeBody is a body of 128 MB. It counts what the server reads.
type hugeBody struct {
	start io.Reader
	read  int64
}

func (e *hugeBody) Read(p []byte) (int, error) {
	if n, err := e.start.Read(p); err == nil {
		return n, nil
	}
	if e.read >= 128<<20 {
		return 0, io.EOF
	}
	for i := range p {
		p[i] = 'a'
	}
	e.read += int64(len(p))
	return len(p), nil
}

// The memory of the server must not depend on what a client sends. Anybody can
// send a login, so its limit is low. docs/REST_API.md, "Request Size".
func TestBodyLimits(t *testing.T) {
	s := newAccessTestServer(t)
	root := requestsOf(t, s, cookieTestRootDN)
	for _, tt := range []struct {
		method, path, start, token string
		limit                      int64
	}{
		{"POST", "/api/v1/auth/bind", `{"dn":"`, "", 64 << 10},
		{"POST", "/api/v1/entries", `{"dn":"`, root.token, 96 << 20},
	} {
		body := &hugeBody{start: strings.NewReader(tt.start)}
		r := httptest.NewRequest(tt.method, tt.path, body)
		if tt.token != "" {
			r.Header.Set("Authorization", "Bearer "+tt.token)
		}
		rec := httptest.NewRecorder()
		s.router.ServeHTTP(rec, r)
		testutil.Equal(t, "status of "+tt.path, rec.Code, http.StatusRequestEntityTooLarge)
		var answer ErrorResponse
		testutil.NoError(t, json.Unmarshal(rec.Body.Bytes(), &answer))
		testutil.Equal(t, "error of "+tt.path, answer.Error, "request_too_large")
		if body.read > tt.limit+64<<10 {
			t.Errorf("%s read %d bytes, the limit is %d", tt.path, body.read, tt.limit)
		}
	}
}

// A photo of some megabytes is no reason to refuse an entry.
func TestLargeValueIsStored(t *testing.T) {
	s := newAccessTestServer(t)
	root := requestsOf(t, s, cookieTestRootDN)
	photo := "/9j/" + strings.Repeat("AAAA", 2<<20)
	status, _ := root.send(http.MethodPatch, entryPath(accessTestBob),
		`{"changes":[{"operation":"replace","attribute":"jpegPhoto","values":[{"base64":"`+photo+`"}]}]}`)
	testutil.Equal(t, "status", status, http.StatusOK)
	testutil.Equal(t, "stored bytes", len(storedValues(t, s.handlers, accessTestBob, "jpegphoto")[0]), 3+3*(2<<20))
}
