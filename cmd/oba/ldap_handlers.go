package main

import (
	"errors"
	"time"

	"github.com/KilimcininKorOglu/oba/internal/backend"
	"github.com/KilimcininKorOglu/oba/internal/filter"
	"github.com/KilimcininKorOglu/oba/internal/ldap"
	"github.com/KilimcininKorOglu/oba/internal/server"
	"github.com/KilimcininKorOglu/oba/internal/storage"
	"github.com/KilimcininKorOglu/oba/internal/storage/engine"
	"github.com/KilimcininKorOglu/oba/internal/storage/stream"
)

// ldapHandlers answers LDAP operations from the backend. Its interface holds no
// operation without an access check, so each one runs in the session of the
// connected user.
type ldapHandlers struct {
	backend backend.Backend
}

// setupHandlers configures the LDAP operation handlers with backend integration.
// baseDN is the naming context that the root DSE shows.
func setupHandlers(h *server.Handler, be backend.Backend, baseDN string) {
	handlers := &ldapHandlers{backend: be}
	rootDSE := server.NewRootDSEProvider(server.NewRootDSEConfig().
		WithNamingContexts(baseDN).
		WithVendorVersion(version).
		WithSupportedControls(server.PersistentSearchOID))

	h.SetBindHandler(handlers.bind)
	h.SetSearchHandler(func(conn *server.Connection, req *ldap.SearchRequest) *server.SearchResult {
		if server.IsRootDSESearch(req) {
			entry := server.FilterRootDSEAttributes(rootDSE.GetSearchEntry(), req.Attributes, req.TypesOnly)
			return &server.SearchResult{OperationResult: *operationResult(nil), Entries: []*server.SearchEntry{entry}}
		}
		return handlers.search(conn, req)
	})
	h.SetAddHandler(handlers.add)
	h.SetDeleteHandler(handlers.delete)
	h.SetModifyHandler(handlers.modify)
}

// ldapResults maps backend errors to LDAP results.
var ldapResults = []struct {
	err     error
	code    ldap.ResultCode
	message string
}{
	{backend.ErrInsufficientAccess, ldap.ResultInsufficientAccessRights, "insufficient access rights"},
	{backend.ErrEntryExists, ldap.ResultEntryAlreadyExists, "entry already exists"},
	{backend.ErrEntryNotFound, ldap.ResultNoSuchObject, "entry not found"},
	{backend.ErrNotAllowedOnNonLeaf, ldap.ResultNotAllowedOnNonLeaf, "entry has children"},
	{backend.ErrSizeLimitExceeded, ldap.ResultSizeLimitExceeded, "size limit exceeded"},
	{backend.ErrTimeLimitExceeded, ldap.ResultTimeLimitExceeded, "time limit exceeded"},
	{backend.ErrPasswordRefused, ldap.ResultConstraintViolation, ""},
	{engine.ErrEntryTooLarge, ldap.ResultAdminLimitExceeded, ""},
}

// operationResult returns the LDAP result for a backend error, or success for
// nil.
func operationResult(err error) *server.OperationResult {
	if err == nil {
		return &server.OperationResult{ResultCode: ldap.ResultSuccess}
	}
	for _, m := range ldapResults {
		if errors.Is(err, m.err) {
			message := m.message
			if message == "" {
				message = err.Error()
			}
			return &server.OperationResult{ResultCode: m.code, DiagnosticMessage: message}
		}
	}
	return &server.OperationResult{ResultCode: ldap.ResultOperationsError, DiagnosticMessage: err.Error()}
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

func (h *ldapHandlers) search(conn *server.Connection, req *ldap.SearchRequest) *server.SearchResult {
	entries, err := h.backend.As(conn.BindDN()).Search(backend.SearchRequest{
		BaseDN:    req.BaseObject,
		Scope:     storage.Scope(req.Scope),
		Filter:    convertSearchFilter(req.Filter),
		SizeLimit: req.SizeLimit,
		TimeLimit: time.Duration(req.TimeLimit) * time.Second,
	})

	// A search that ends at a limit has entries and an error.
	result := &server.SearchResult{OperationResult: *operationResult(err)}
	selector := server.NewAttributeSelector(req.Attributes)
	for _, entry := range entries {
		result.Entries = append(result.Entries, searchEntry(entry, selector, req.TypesOnly))
	}
	return result
}

func (h *ldapHandlers) add(conn *server.Connection, req *ldap.AddRequest) *server.OperationResult {
	entry := backend.NewEntry(req.Entry)
	for _, attr := range req.Attributes {
		entry.SetAttribute(attr.Type, toStrings(attr.Values)...)
	}
	return operationResult(h.backend.As(conn.BindDN()).Add(entry))
}

func (h *ldapHandlers) delete(conn *server.Connection, req *ldap.DeleteRequest) *server.OperationResult {
	return operationResult(h.backend.As(conn.BindDN()).Delete(req.DN))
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
	return operationResult(h.backend.As(conn.BindDN()).Modify(req.Object, changes))
}

// persistentSearchView gives a persistent search the same view of the directory
// that the user of the connection has in a normal search.
type persistentSearchView struct {
	backend *backend.ObaBackend
}

func (v persistentSearchView) Watch(filter stream.WatchFilter) *stream.Subscriber {
	return v.backend.Watch(filter)
}

func (v persistentSearchView) Unwatch(id stream.SubscriberID) { v.backend.Unwatch(id) }

func (v persistentSearchView) Search(conn *server.Connection, req *ldap.SearchRequest) *server.SearchResult {
	return (&ldapHandlers{backend: v.backend}).search(conn, req)
}

func (v persistentSearchView) Show(conn *server.Connection, req *ldap.SearchRequest, stored *storage.Entry) *server.SearchEntry {
	entry := v.backend.As(conn.BindDN()).Show(stored, convertSearchFilter(req.Filter))
	if entry == nil {
		return nil
	}
	return searchEntry(entry, server.NewAttributeSelector(req.Attributes), req.TypesOnly)
}

func (v persistentSearchView) CanFind(conn *server.Connection, dn string) bool {
	return v.backend.As(conn.BindDN()).CanFind(dn)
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

// searchEntry builds a search result with the attributes that the client asked
// for.
func searchEntry(entry *backend.Entry, selector *server.AttributeSelector, typesOnly bool) *server.SearchEntry {
	result := &server.SearchEntry{DN: entry.DN}
	for name, values := range entry.Attributes {
		if !selector.Selects(name) {
			continue
		}
		attribute := ldap.Attribute{Type: name}
		if !typesOnly {
			for _, value := range values {
				attribute.Values = append(attribute.Values, []byte(value))
			}
		}
		result.Attributes = append(result.Attributes, attribute)
	}
	return result
}
