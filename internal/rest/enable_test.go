package rest

import (
	"net/http"
	"strings"
	"testing"

	"github.com/KilimcininKorOglu/oba/internal/testutil"
)

// docs/REST_API.md: enable removes obaDisabled. It works again and again for an
// account, but an account that does not exist cannot be enabled.
func TestEnableEntry(t *testing.T) {
	root := requestsOf(t, newAccessTestServer(t), cookieTestRootDN)
	for _, tt := range []struct {
		dn, action string
		status     int
	}{
		{accessTestBob, "enable", http.StatusOK},
		{accessTestBob, "disable", http.StatusOK},
		{accessTestBob, "enable", http.StatusOK},
		{accessTestCarol, "enable", http.StatusNotFound},
		{accessTestCarol, "disable", http.StatusNotFound},
	} {
		status, body := root.send(http.MethodPost, entryPath(tt.dn)+"/"+tt.action, "")
		testutil.Equal(t, tt.action+" "+tt.dn+" "+body, status, tt.status)
	}
	status, _ := root.send(http.MethodGet, entryPath(accessTestCarol), "")
	testutil.Equal(t, "the missing entry", status, http.StatusNotFound)
}

func TestMoveBelowAMissingParent(t *testing.T) {
	root := requestsOf(t, newAccessTestServer(t), cookieTestRootDN)
	status, body := root.send(http.MethodPost, entryPath(accessTestBob)+"/move",
		`{"newRDN":"uid=bob","deleteOldRDN":true,"newSuperior":"ou=none,ou=users,dc=example,dc=com"}`)
	testutil.Equal(t, "status", status, http.StatusNotFound)
	testutil.Equal(t, body+" names the parent", strings.Contains(body, `"new_superior_not_found"`), true)
	status, _ = root.send(http.MethodGet, entryPath(accessTestBob), "")
	testutil.Equal(t, "the entry stays", status, http.StatusOK)
}

// docs/REST_API.md: the equality of the type counts, and an entry without the
// attribute gives false.
func TestCompareAnswers(t *testing.T) {
	root := requestsOf(t, newAccessTestServer(t), cookieTestRootDN)
	for assertion, want := range map[string]bool{
		`"attribute":"cn","value":"BOB"`:     true,
		`"attribute":"cn","value":"Alice"`:   false,
		`"attribute":"title","value":"Boss"`: false,
	} {
		answer := root.decode(http.MethodPost, "/api/v1/compare", `{"dn":"`+accessTestBob+`",`+assertion+`}`)
		testutil.Equal(t, assertion, answer["match"], any(want))
	}
}

func TestModifyErrorsHaveTheirCodes(t *testing.T) {
	root := requestsOf(t, newAccessTestServer(t), cookieTestRootDN)
	for _, tt := range []struct {
		change, code string
		status       int
	}{
		{`{"operation":"delete","attribute":"title"}`, "no_such_attribute", http.StatusBadRequest},
		{`{"operation":"add","attribute":"cn","values":["bob"]}`, "value_exists", http.StatusConflict},
		{`{"operation":"replace","attribute":"entryUUID","values":["x"]}`, "read_only_attribute", http.StatusBadRequest},
		{`{"operation":"delete","attribute":"uid"}`, "not_allowed_on_rdn", http.StatusBadRequest},
		{`{"operation":"add","attribute":"telephoneNumber","values":["abc"]}`, "invalid_attribute_syntax", http.StatusBadRequest},
		{`{"operation":"delete","attribute":"sn"}`, "object_class_violation", http.StatusBadRequest},
		{`{"operation":"replace","attribute":"objectClass","values":["person"]}`, "object_class_mods_prohibited", http.StatusBadRequest},
		{`{"operation":"add","attribute":"preferredLanguage","values":["tr","en"]}`, "single_value", http.StatusBadRequest},
	} {
		_, before := root.send(http.MethodGet, entryPath(accessTestBob), "")
		status, body := root.send(http.MethodPatch, entryPath(accessTestBob), `{"changes":[`+tt.change+`]}`)
		testutil.Equal(t, tt.change+": status", status, tt.status)
		testutil.Equal(t, body+" names "+tt.code, strings.Contains(body, `"`+tt.code+`"`), true)
		_, after := root.send(http.MethodGet, entryPath(accessTestBob), "")
		testutil.Equal(t, "entry", after, before)
	}
}
