package rest

import (
	"encoding/json"
	"net/http"
	"reflect"
	"strings"
	"testing"

	"github.com/KilimcininKorOglu/oba/internal/testutil"
)

const shoeField = `{"name":"shoeSize","type":"number","singleValue":true,"objectClass":"companyEmployee"}`

func (a *accessTest) schema() SchemaResponse {
	a.t.Helper()
	status, body := a.send(http.MethodGet, schemaPath, "")
	testutil.Equal(a.t, "status of the schema", status, http.StatusOK)
	var s SchemaResponse
	testutil.NoError(a.t, json.Unmarshal([]byte(body), &s))
	return s
}

// docs/REST_API.md: a field works at once, and it goes away only when nobody uses it.
func TestFieldFromAddToRemoval(t *testing.T) {
	s := newAccessTestServer(t)
	root := requestsOf(t, s, cookieTestRootDN)
	if got := root.schema(); !reflect.DeepEqual(got, SchemaResponse{Attributes: []SchemaField{}, ObjectClasses: []SchemaClass{}}) {
		t.Errorf("schema at the start = %+v, want no own definition", got)
	}
	status, body := root.send(http.MethodPost, schemaPath+"/attributes", shoeField)
	testutil.Equal(t, "add: "+body, status, http.StatusCreated)
	status, body = root.send(http.MethodPost, schemaPath+"/attributes", strings.Replace(shoeField, "shoeSize", "deskNumber", 1))
	testutil.Equal(t, "add another: "+body, status, http.StatusCreated)

	own := root.schema()
	want := SchemaResponse{
		Attributes: []SchemaField{
			{OID: own.Attributes[0].OID, Name: "deskNumber", Type: "number", SingleValue: true, ObjectClasses: []string{"companyEmployee"}},
			{OID: own.Attributes[1].OID, Name: "shoeSize", Type: "number", SingleValue: true, ObjectClasses: []string{"companyEmployee"}},
		},
		ObjectClasses: []SchemaClass{{OID: own.ObjectClasses[0].OID, Name: "companyEmployee", Attributes: []string{"shoeSize", "deskNumber"}}},
	}
	if !reflect.DeepEqual(own, want) {
		t.Errorf("schema = %+v, want %+v", own, want)
	}

	status, body = root.send(http.MethodPatch, entryPath(accessTestBob),
		`{"changes":[{"operation":"add","attribute":"objectClass","values":["companyEmployee"]},{"operation":"add","attribute":"shoeSize","values":["42"]}]}`)
	testutil.Equal(t, "use: "+body, status, http.StatusOK)
	status, body = root.send(http.MethodDelete, schemaPath+"/"+own.Attributes[1].OID, "")
	if status != http.StatusConflict || !strings.Contains(body, `"definition_in_use"`) || !strings.Contains(body, "entries: 1") {
		t.Errorf("remove a used field = %d %s, want 409 with the number", status, body)
	}
	if got := root.schema(); !reflect.DeepEqual(got, want) {
		t.Errorf("schema after the refusal = %+v, want %+v", got, want)
	}
	status, body = root.send(http.MethodDelete, schemaPath+"/"+own.Attributes[0].OID, "")
	testutil.Equal(t, "remove: "+body, status, http.StatusOK)
	testutil.Equal(t, "fields that are left", len(root.schema().Attributes), 1)
}

func TestWrongSchemaRequests(t *testing.T) {
	s := newAccessTestServer(t)
	root := requestsOf(t, s, cookieTestRootDN)
	bob := requestsOf(t, s, accessTestBob)
	nobody := &accessTest{t: t, server: s}
	for name, tt := range map[string]struct {
		client             *accessTest
		method, path, body string
		status             int
	}{
		"user reads":     {bob, http.MethodGet, "", "", http.StatusForbidden},
		"user adds":      {bob, http.MethodPost, "/attributes", shoeField, http.StatusForbidden},
		"user removes":   {bob, http.MethodDelete, "/2.5.4.3", "", http.StatusForbidden},
		"nobody adds":    {nobody, http.MethodPost, "/attributes", shoeField, http.StatusUnauthorized},
		"standard type":  {root, http.MethodDelete, "/2.5.4.3", "", http.StatusNotFound},
		"wrong OID":      {root, http.MethodDelete, "/..%2Fconfig", "", http.StatusNotFound},
		"wrong name":     {root, http.MethodPost, "/attributes", strings.Replace(shoeField, "shoeSize", "şube", 1), http.StatusBadRequest},
		"wrong type":     {root, http.MethodPost, "/attributes", strings.Replace(shoeField, "number", "photo", 1), http.StatusBadRequest},
		"standard name":  {root, http.MethodPost, "/attributes", strings.Replace(shoeField, "shoeSize", "mail", 1), http.StatusBadRequest},
		"standard class": {root, http.MethodPost, "/attributes", strings.Replace(shoeField, "companyEmployee", "person", 1), http.StatusBadRequest},
		"no JSON":        {root, http.MethodPost, "/attributes", "x", http.StatusBadRequest},
	} {
		if status, body := tt.client.send(tt.method, schemaPath+tt.path, tt.body); status != tt.status {
			t.Errorf("%s = %d %s, want %d", name, status, body, tt.status)
		}
	}
	testutil.Equal(t, "own attributes", len(root.schema().Attributes), 0)
}
