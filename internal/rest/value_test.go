package rest

import (
	"encoding/json"
	"net/http"
	"reflect"
	"slices"
	"strings"
	"testing"

	"github.com/KilimcininKorOglu/oba/internal/testutil"
)

// docs/REST_API.md, "Attribute Values": text is a string, and a value that is no
// UTF-8 text is {"base64": "..."} (RFC 4648, 4).
const (
	photo     = "\xFF\xD8\xFF\xE0"
	photoJSON = `{"base64":"/9j/4A=="}`
	sound     = "\xFF\x00\x80"
	soundJSON = `{"base64":"/wCA"}`
)

// attributesOf decodes the entry in an answer without the types of this package.
func attributesOf(t *testing.T, body string) map[string]any {
	t.Helper()
	var answer struct {
		Attributes map[string]any
		Entries    []struct{ Attributes map[string]any }
	}
	line, _, _ := strings.Cut(body, "\n") // A stream has one entry on each line.
	testutil.NoError(t, json.Unmarshal([]byte(line), &answer))
	if len(answer.Entries) > 0 {
		return answer.Entries[0].Attributes
	}
	return answer.Attributes
}

func TestBinaryValuesStayWhole(t *testing.T) {
	s := newAccessTestServer(t)
	root := requestsOf(t, s, cookieTestRootDN)
	check := func(what string, wantStatus, status int, body string) {
		t.Helper()
		testutil.Equal(t, what+": status", status, wantStatus)
		attributes := attributesOf(t, body)
		for name, want := range map[string]any{
			"jpegPhoto":   []any{map[string]any{"base64": "/9j/4A=="}},
			"audio":       []any{map[string]any{"base64": "/wCA"}},
			"description": []any{"Ayşe ₺ \x00 \"<a>\""},
		} {
			if !reflect.DeepEqual(attributes[name], want) {
				t.Errorf("%s: %s = %v, want %v", what, name, attributes[name], want)
			}
		}
	}

	status, body := root.send(http.MethodPost, "/api/v1/entries", `{"dn":"`+accessTestCarol+`","attributes":{
		"objectClass":["inetOrgPerson"],"uid":["carol"],"cn":["Carol"],"sn":["Smith"],
		"description":["Ayşe ₺ \u0000 \"<a>\""],"jpegPhoto":[`+photoJSON+`],"audio":[`+soundJSON+`]}}`)
	check("add", http.StatusCreated, status, body)
	h := s.handlers
	testutil.Equal(t, "stored photo", storedValues(t, h, accessTestCarol, "jpegphoto")[0], photo)
	testutil.Equal(t, "stored sound", storedValues(t, h, accessTestCarol, "audio")[0], sound)

	search := "?scope=base&baseDN=uid%3Dcarol%2Cou%3Dusers%2Cdc%3Dexample%2Cdc%3Dcom"
	for _, path := range []string{entryPath(accessTestCarol), "/api/v1/search" + search, "/api/v1/search/stream" + search} {
		status, body := root.send(http.MethodGet, path, "")
		check(path, http.StatusOK, status, body)
	}

	// Text can have the form of a binary value too.
	for _, value := range []string{`"Text"`, `{"base64":"VGV4dA=="}`} {
		status, body := root.send(http.MethodPatch, entryPath(accessTestCarol),
			`{"changes":[{"operation":"replace","attribute":"title","values":[`+value+`]}]}`)
		testutil.Equal(t, "replace with "+value, status, http.StatusOK)
		if got := attributesOf(t, body)["title"]; !reflect.DeepEqual(got, []any{"Text"}) {
			t.Errorf("title after %s = %v, want the text", value, got)
		}
	}

	for value, want := range map[string]string{soundJSON: `"match":true`, `{"base64":"/wCB"}`: `"match":false`} {
		status, body := root.send(http.MethodPost, "/api/v1/compare", `{"dn":"`+accessTestCarol+`","attribute":"audio","value":`+value+`}`)
		if status != http.StatusOK || !strings.Contains(body, want) {
			t.Errorf("compare with %s = %d %s, want %s", value, status, body, want)
		}
	}

	status, body = root.send(http.MethodPost, "/api/v1/bulk", `{"operations":[{"operation":"modify","dn":"`+accessTestCarol+`",
		"changes":[{"operation":"replace","attribute":"audio","values":[`+photoJSON+`]}]}]}`)
	testutil.Equal(t, "bulk change "+body, status, http.StatusOK)
	testutil.Equal(t, "sound after the bulk change", storedValues(t, h, accessTestCarol, "audio")[0], photo)
}

func TestInvalidValues(t *testing.T) {
	s := newAccessTestServer(t)
	root := requestsOf(t, s, cookieTestRootDN)
	for _, value := range []string{
		`{}`, `{"base64":null}`, `{"base64":5}`, `{"base64":"/wC"}`, `{"base64":"/wC*"}`, `{"base64":"/wB="}`,
		`{"base64":"_-A="}`, `{"base64":"/wCA","type":"x"}`, `null`, `5`, `true`, `["x"]`, "\"\xFF\"",
	} {
		change := `[{"operation":"replace","attribute":"cn","values":[` + value + `]}]`
		for path, request := range map[string][2]string{
			entryPath(bulkTestDN): {http.MethodPatch, `{"changes":` + change + `}`},
			"/api/v1/bulk":        {http.MethodPost, `{"operations":[{"operation":"modify","dn":"` + bulkTestDN + `","changes":` + change + `}]}`},
			"/api/v1/compare":     {http.MethodPost, `{"dn":"` + bulkTestDN + `","attribute":"cn","value":` + value + `}`},
			"/api/v1/entries":     {http.MethodPost, `{"dn":"cn=x,dc=example,dc=com","attributes":{"objectClass":["device"],"cn":["x",` + value + `]}}`},
		} {
			status, body := root.send(request[0], path, request[1])
			if status != http.StatusBadRequest {
				t.Errorf("%s with %q = %d %s, want 400", path, value, status, body)
			}
		}
	}
	if got := storedValues(t, s.handlers, bulkTestDN, "cn"); !slices.Equal(got, []string{"Alice"}) {
		t.Errorf("cn after the refused requests = %q, want the old value", got)
	}
	status, _ := root.send(http.MethodGet, entryPath("cn=x,dc=example,dc=com"), "")
	testutil.Equal(t, "entry of a refused request", status, http.StatusNotFound)
}
