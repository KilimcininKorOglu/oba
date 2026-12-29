package rest

import (
	"net/http"
	"slices"

	"github.com/KilimcininKorOglu/oba/internal/schema"
)

const schemaPath = "/api/v1/schema"

// SchemaField is an own attribute of the directory.
type SchemaField struct {
	OID           string   `json:"oid"`
	Name          string   `json:"name"`
	Type          string   `json:"type"` // text, number, date, boolean or the OID of another syntax
	SingleValue   bool     `json:"singleValue"`
	ObjectClasses []string `json:"objectClasses"` // The own classes that allow it
}

// SchemaClass is an own object class.
type SchemaClass struct {
	OID        string   `json:"oid"`
	Name       string   `json:"name"`
	Attributes []string `json:"attributes"`
}

// SchemaResponse holds the own definitions. The standard ones are not in it.
type SchemaResponse struct {
	Attributes    []SchemaField `json:"attributes"`
	ObjectClasses []SchemaClass `json:"objectClasses"`
}

func ownSchema(s *schema.Schema) SchemaResponse {
	response := SchemaResponse{Attributes: []SchemaField{}, ObjectClasses: []SchemaClass{}}
	for _, class := range s.OwnClasses() {
		response.ObjectClasses = append(response.ObjectClasses, SchemaClass{OID: class.OID, Name: class.CanonicalName(), Attributes: s.Allowed(class)})
	}
	for _, at := range s.OwnTypes() {
		field := SchemaField{OID: at.OID, Name: at.CanonicalName(), Type: schema.FieldType(at.Syntax), SingleValue: at.SingleValue, ObjectClasses: []string{}}
		for _, class := range response.ObjectClasses {
			if slices.Contains(class.Attributes, field.Name) {
				field.ObjectClasses = append(field.ObjectClasses, class.Name)
			}
		}
		response.Attributes = append(response.Attributes, field)
	}
	return response
}

// HandleGetSchema handles GET /api/v1/schema
func (h *Handlers) HandleGetSchema(w http.ResponseWriter, r *http.Request) {
	h.requestCount.Add(1)
	writeJSON(w, http.StatusOK, ownSchema(h.session(r).Schema()))
}

// HandleAddField handles POST /api/v1/schema/attributes
func (h *Handlers) HandleAddField(w http.ResponseWriter, r *http.Request) {
	h.requestCount.Add(1)
	var body struct {
		Name        string `json:"name"`
		Type        string `json:"type"`
		SingleValue bool   `json:"singleValue"`
		ObjectClass string `json:"objectClass"`
	}
	if !readBody(w, r, maxBodySize, &body) {
		return
	}
	session := h.session(r)
	field := schema.Field{Name: body.Name, Type: body.Type, SingleValue: body.SingleValue, Class: body.ObjectClass}
	if err := session.AddField(r.Context(), field); err != nil {
		status, code, msg := mapBackendError(err)
		writeError(w, status, code, msg)
		return
	}
	h.auditLog(r, "attribute added to the schema", "attribute", body.Name, "objectClass", body.ObjectClass)
	writeJSON(w, http.StatusCreated, ownSchema(session.Schema()))
}

// HandleRemoveDefinition handles DELETE /api/v1/schema/{oid}
func (h *Handlers) HandleRemoveDefinition(w http.ResponseWriter, r *http.Request) {
	h.requestCount.Add(1)
	session, oid := h.session(r), Param(r, "oid")
	if err := session.RemoveDefinition(r.Context(), oid); err != nil {
		status, code, msg := mapBackendError(err)
		writeError(w, status, code, msg)
		return
	}
	h.auditLog(r, "definition removed from the schema", "oid", oid)
	writeJSON(w, http.StatusOK, ownSchema(session.Schema()))
}
