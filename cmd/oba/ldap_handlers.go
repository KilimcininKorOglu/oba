package main

import (
	"errors"

	"github.com/KilimcininKorOglu/oba/internal/backend"
	"github.com/KilimcininKorOglu/oba/internal/filter"
	"github.com/KilimcininKorOglu/oba/internal/ldap"
	"github.com/KilimcininKorOglu/oba/internal/server"
)

// ldapHandlers answers LDAP operations from the backend.
type ldapHandlers struct {
	backend backend.Backend
}

// setupHandlers configures the LDAP operation handlers with backend integration.
func setupHandlers(h *server.Handler, be backend.Backend) {
	handlers := &ldapHandlers{backend: be}
	h.SetBindHandler(handlers.bind)
	h.SetSearchHandler(handlers.search)
	h.SetAddHandler(handlers.add)
	h.SetDeleteHandler(handlers.delete)
	h.SetModifyHandler(handlers.modify)
}

// operationResult returns the LDAP result for a backend error, or success for
// nil.
func operationResult(err error) *server.OperationResult {
	switch {
	case err == nil:
		return &server.OperationResult{ResultCode: ldap.ResultSuccess}
	case errors.Is(err, backend.ErrEntryExists):
		return &server.OperationResult{
			ResultCode:        ldap.ResultEntryAlreadyExists,
			DiagnosticMessage: "entry already exists",
		}
	case errors.Is(err, backend.ErrEntryNotFound):
		return &server.OperationResult{
			ResultCode:        ldap.ResultNoSuchObject,
			DiagnosticMessage: "entry not found",
		}
	default:
		return &server.OperationResult{
			ResultCode:        ldap.ResultOperationsError,
			DiagnosticMessage: err.Error(),
		}
	}
}

func (h *ldapHandlers) bind(_ *server.Connection, req *ldap.BindRequest) *server.OperationResult {
	if req.IsAnonymous() {
		return operationResult(nil)
	}

	// Check if account is locked
	if h.backend.IsAccountLocked(req.Name) {
		return &server.OperationResult{
			ResultCode:        ldap.ResultInvalidCredentials,
			DiagnosticMessage: "account is locked due to too many failed attempts",
		}
	}

	if err := h.backend.Bind(req.Name, string(req.SimplePassword)); err != nil {
		h.backend.RecordAuthFailure(req.Name)
		return &server.OperationResult{
			ResultCode:        ldap.ResultInvalidCredentials,
			DiagnosticMessage: "invalid credentials",
		}
	}

	h.backend.RecordAuthSuccess(req.Name)
	return operationResult(nil)
}

func (h *ldapHandlers) search(_ *server.Connection, req *ldap.SearchRequest) *server.SearchResult {
	entries, err := h.backend.Search(req.BaseObject, int(req.Scope), convertSearchFilter(req.Filter))
	if err != nil {
		return &server.SearchResult{
			OperationResult: server.OperationResult{
				ResultCode:        ldap.ResultOperationsError,
				DiagnosticMessage: err.Error(),
			},
		}
	}

	// Convert backend entries to server entries
	serverEntries := make([]*server.SearchEntry, len(entries))
	for i, entry := range entries {
		serverEntries[i] = &server.SearchEntry{
			DN:         entry.DN,
			Attributes: convertAttributes(entry),
		}
	}
	return &server.SearchResult{
		OperationResult: server.OperationResult{ResultCode: ldap.ResultSuccess},
		Entries:         serverEntries,
	}
}

func (h *ldapHandlers) add(conn *server.Connection, req *ldap.AddRequest) *server.OperationResult {
	entry := backend.NewEntry(req.Entry)
	for _, attr := range req.Attributes {
		entry.SetAttribute(attr.Type, toStrings(attr.Values)...)
	}
	return operationResult(h.backend.AddWithBindDN(entry, conn.BindDN()))
}

func (h *ldapHandlers) delete(_ *server.Connection, req *ldap.DeleteRequest) *server.OperationResult {
	hasChildren, err := h.backend.HasChildren(req.DN)
	if err != nil {
		return &server.OperationResult{
			ResultCode:        ldap.ResultOperationsError,
			DiagnosticMessage: err.Error(),
		}
	}
	if hasChildren {
		return &server.OperationResult{
			ResultCode:        ldap.ResultNotAllowedOnNonLeaf,
			DiagnosticMessage: "entry has children",
		}
	}
	return operationResult(h.backend.Delete(req.DN))
}

func (h *ldapHandlers) modify(conn *server.Connection, req *ldap.ModifyRequest) *server.OperationResult {
	changes := make([]backend.Modification, len(req.Changes))
	for i, change := range req.Changes {
		changes[i] = backend.Modification{
			Type:      backend.ModificationType(change.Operation),
			Attribute: change.Attribute.Type,
			Values:    toStrings(change.Attribute.Values),
		}
	}
	return operationResult(h.backend.ModifyWithBindDN(req.Object, changes, conn.BindDN()))
}

// toStrings converts attribute values to strings.
func toStrings(values [][]byte) []string {
	result := make([]string, len(values))
	for i, v := range values {
		result[i] = string(v)
	}
	return result
}

// convertSearchFilter converts an LDAP search filter to a backend filter.
func convertSearchFilter(sf *ldap.SearchFilter) *filter.Filter {
	if sf == nil {
		return nil
	}

	f := &filter.Filter{
		Type:      filter.FilterType(sf.Type),
		Attribute: sf.Attribute,
		Value:     sf.Value,
		Child:     convertSearchFilter(sf.Child),
	}

	if sf.Substrings != nil {
		f.Substring = &filter.SubstringFilter{
			Attribute: sf.Attribute,
			Initial:   sf.Substrings.Initial,
			Any:       sf.Substrings.Any,
			Final:     sf.Substrings.Final,
		}
	}

	for _, child := range sf.Children {
		f.Children = append(f.Children, convertSearchFilter(child))
	}

	return f
}

// convertAttributes converts backend entry attributes to LDAP attributes.
func convertAttributes(entry *backend.Entry) []ldap.Attribute {
	attrs := make([]ldap.Attribute, 0, len(entry.Attributes))
	for name, values := range entry.Attributes {
		byteValues := make([][]byte, len(values))
		for i, v := range values {
			byteValues[i] = []byte(v)
		}
		attrs = append(attrs, ldap.Attribute{
			Type:   name,
			Values: byteValues,
		})
	}
	return attrs
}
