package rest

import (
	"encoding/json"
	"errors"
	"net/http"
	"testing"

	"github.com/KilimcininKorOglu/oba/internal/backend"
	"github.com/KilimcininKorOglu/oba/internal/testutil"
)

// RFC 3986, 2.4: a path is decoded once. The name of an entry can hold the
// percent sign and the slash.
func TestPathNamesOneEntry(t *testing.T) {
	const base = ",dc=example,dc=com"
	s := newAccessTestServer(t)
	root := s.handlers.backend.As(cookieTestRootDN)
	for _, name := range []string{"50A", "50%41", "100%", "a/b", "a%2Fb", "http://example.com/x"} {
		entry := backend.NewEntry("cn=" + name + base)
		entry.SetAttribute("objectClass", "device")
		entry.SetAttribute("cn", name)
		testutil.NoError(t, root.Add(entry))
	}

	admin := requestsOf(t, s, cookieTestRootDN)
	for _, name := range []string{"50%41", "100%", "a/b", "a%2Fb", "http://example.com/x"} {
		path := entryPath("cn=" + name + base)
		status, body := admin.send(http.MethodGet, path, "")
		testutil.Equal(t, "status of GET "+name, status, http.StatusOK)
		var got Entry
		testutil.NoError(t, json.Unmarshal([]byte(body), &got))
		testutil.Equal(t, "cn", string(got.Attributes["cn"][0]), name)

		for _, request := range []struct {
			method, path, body string
			status             int
		}{
			{http.MethodPatch, path, replaceBody("description", name), http.StatusOK},
			{http.MethodPatch, path, replaceBody("l", name), http.StatusOK},
			{http.MethodPost, path + "/disable", "", http.StatusOK},
			{http.MethodPost, path + "/unlock", "", http.StatusOK},
			{http.MethodGet, path + "/lock-status", "", http.StatusOK},
			{http.MethodPost, path + "/enable", "", http.StatusOK},
			{http.MethodDelete, path, "", http.StatusNoContent},
		} {
			status, body := admin.send(request.method, request.path, request.body)
			if status != request.status {
				t.Errorf("%s %s = %d %s, want %d", request.method, request.path, status, body, request.status)
			}
		}
		if _, err := root.Get("cn=" + name + base); !errors.Is(err, backend.ErrEntryNotFound) {
			t.Errorf("get %q after the delete: %v", name, err)
		}
	}

	other := testutil.Must(root.Get("cn=50A" + base))(t)
	testutil.Equal(t, "description of the other entry", other.HasAttribute("description"), false)
}
