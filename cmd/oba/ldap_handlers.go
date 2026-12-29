package main

import (
	"cmp"
	"context"
	"errors"
	"time"

	"github.com/KilimcininKorOglu/oba/internal/backend"
	"github.com/KilimcininKorOglu/oba/internal/config"
	"github.com/KilimcininKorOglu/oba/internal/filter"
	"github.com/KilimcininKorOglu/oba/internal/ldap"
	"github.com/KilimcininKorOglu/oba/internal/server"
	"github.com/KilimcininKorOglu/oba/internal/storage"
	"github.com/KilimcininKorOglu/oba/internal/storage/stream"
)

const (
	// trueFalseFiltersOID is the feature of RFC 4526: AND and OR without a filter.
	trueFalseFiltersOID = "1.3.6.1.4.1.4203.1.5.3"

	// The features of RFC 3866, 4: attributes with language tags, and searches for
	// a range of tags.
	languageTagsOID   = "1.3.6.1.4.1.4203.1.5.4"
	languageRangesOID = "1.3.6.1.4.1.4203.1.5.5"
)

// ldapHandlers answers LDAP operations from the backend. Its interface holds no
// operation without an access check, so each one runs in the session of the
// connected user.
type ldapHandlers struct {
	backend backend.Backend
	// allowPlaintextBind accepts passwords on connections without TLS.
	allowPlaintextBind bool
}

// setupHandlers configures the LDAP operation handlers with backend integration.
func setupHandlers(h *server.Handler, be backend.Backend, cfg *config.Config) error {
	handlers := &ldapHandlers{backend: be, allowPlaintextBind: cfg.Security.AllowPlaintextBind}
	rootDSE := server.NewRootDSEProvider(server.NewRootDSEConfig().
		WithNamingContexts(cfg.Directory.BaseDN).
		WithSubschemaSubentry(backend.SubschemaDN).
		WithExtendedDispatcher(h.Extended()).
		WithVendorVersion(version).
		WithSupportedControls(server.PersistentSearchOID).
		WithSupportedFeatures(trueFalseFiltersOID, languageTagsOID, languageRangesOID))

	h.SetUserCheck(handlers.checkUser)
	h.SetBindHandler(handlers.bind)
	h.SetSearchHandler(func(ctx context.Context, conn *server.Connection, req *ldap.SearchRequest) *server.SearchResult {
		if server.IsRootDSESearch(req) {
			entry := server.FilterRootDSEAttributes(rootDSE.GetSearchEntry(), req.Attributes, req.TypesOnly)
			return &server.SearchResult{OperationResult: *operationResult(nil), Entries: []*server.SearchEntry{entry}}
		}
		return handlers.search(ctx, conn, req)
	})
	h.SetAddHandler(handlers.add)
	h.SetDeleteHandler(handlers.delete)
	h.SetModifyHandler(handlers.modify)
	h.SetModifyDNHandler(handlers.modifyDN)
	h.SetCompareHandler(handlers.compare)
	return errors.Join(
		h.Extended().Register(server.NewWhoAmIHandler()),
		h.Extended().RegisterFunc(server.PasswordModifyOID, handlers.changePassword),
	)
}

// changePassword serves the Password Modify operation (RFC 3062). The operation
// does not protect the passwords by itself, so it needs a TLS connection.
func (h *ldapHandlers) changePassword(conn *server.Connection, req *server.ExtendedRequest) (*server.ExtendedResponse, error) {
	if !conn.IsTLS() {
		return server.RefuseExtended(ldap.ResultConfidentialityRequired, "a password change needs a TLS connection"), nil
	}
	if conn.BindDN() == "" {
		return server.RefuseExtended(ldap.ResultUnwillingToPerform, "a password change needs a login"), nil
	}
	change, err := server.ParsePasswordModifyRequest(req.Value)
	if err != nil {
		return server.RefuseExtended(ldap.ResultProtocolError, "invalid password modify request"), nil
	}

	dn := conn.BindDN()
	if change.UserIdentity != nil {
		dn = string(change.UserIdentity)
	}
	generated, err := h.backend.As(conn.BindDN()).ChangePassword(dn, optional(change.OldPassword), optional(change.NewPassword))
	if err != nil {
		code, message := backend.LDAPResult(err)
		return server.RefuseExtended(code, message), nil
	}
	response := &server.ExtendedResponse{Result: *operationResult(nil)}
	if generated != "" {
		response.Value, err = server.EncodeGeneratedPassword(generated)
	}
	return response, err
}

// optional returns the text of a field, or nil for one that the client did not
// send.
func optional(field []byte) *string {
	if field == nil {
		return nil
	}
	text := string(field)
	return &text
}

// operationResult returns the LDAP result for a backend error, or success for
// nil.
func operationResult(err error) *server.OperationResult {
	code, message := backend.LDAPResult(err)
	return &server.OperationResult{ResultCode: code, DiagnosticMessage: message}
}

// resultFor returns the LDAP result of an operation on dn. When the entry is
// missing, it names the nearest entry above dn that the user may find.
func resultFor(session *backend.Session, dn string, err error) *server.OperationResult {
	result := operationResult(err)
	if result.ResultCode != ldap.ResultNoSuchObject {
		return result
	}
	matched, err := session.MatchedDN(dn)
	if err != nil {
		return operationResult(err)
	}
	result.MatchedDN = matched
	return result
}

// checkUser returns the reason to end the connection of a user, or nil. The
// result code tells the client to log in again.
func (h *ldapHandlers) checkUser(bindDN string) *server.OperationResult {
	if h.backend.CheckAccount(bindDN) == nil {
		return nil
	}
	return &server.OperationResult{
		ResultCode:        ldap.ResultStrongerAuthRequired,
		DiagnosticMessage: "the login is not valid any more",
	}
}

// refuseBind returns the reason why a bind request cannot be a login at all, or
// nil. Such a request is no failed login of the account that it names. A
// password needs a confidential connection.
func refuseBind(req *ldap.BindRequest, confidential bool) *server.OperationResult {
	refuse := func(code ldap.ResultCode, message string) *server.OperationResult {
		return &server.OperationResult{ResultCode: code, DiagnosticMessage: message}
	}
	switch {
	case req.Version != server.LDAPVersion3:
		return refuse(ldap.ResultProtocolError, "only LDAP version 3 is supported")
	case req.AuthMethod != ldap.AuthMethodSimple:
		return refuse(ldap.ResultAuthMethodNotSupported, "the SASL mechanism is not supported")
	case len(req.SimplePassword) > 0 && !confidential:
		return refuse(ldap.ResultConfidentialityRequired, "a login with a password needs a TLS connection")
	case req.Name != "" && len(req.SimplePassword) == 0:
		// RFC 4513, 5.1.2: a client could take the success for a login.
		return refuse(ldap.ResultUnwillingToPerform, "a login needs a password")
	case req.Name == "" && len(req.SimplePassword) > 0:
		return refuse(ldap.ResultInvalidCredentials, "a login needs a name")
	}
	return nil
}

func (h *ldapHandlers) bind(conn *server.Connection, req *ldap.BindRequest) *server.OperationResult {
	if refusal := refuseBind(req, h.allowPlaintextBind || conn.IsTLS()); refusal != nil {
		return refusal
	}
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

func (h *ldapHandlers) search(ctx context.Context, conn *server.Connection, req *ldap.SearchRequest) *server.SearchResult {
	session := h.backend.As(conn.BindDN())
	entries, err := session.Search(ctx, backend.SearchRequest{
		BaseDN:    req.BaseObject,
		Scope:     storage.Scope(req.Scope),
		Filter:    convertSearchFilter(req.Filter),
		SizeLimit: req.SizeLimit,
		TimeLimit: time.Duration(req.TimeLimit) * time.Second,
	})
	if err == nil && len(entries) == 0 && req.BaseObject != "" {
		err = checkBase(ctx, session, req.BaseObject)
	}

	// A search that ends at a limit has entries and an error.
	result := &server.SearchResult{OperationResult: *resultFor(session, req.BaseObject, err)}
	selection := h.backend.Select(req.Attributes...)
	for _, entry := range entries {
		result.Entries = append(result.Entries, searchEntry(entry, selection, req.TypesOnly))
	}
	return result
}

// checkBase returns ErrEntryNotFound for a search base that is missing. A base
// that the user may not find gives the same answer, unless the user may find an
// entry below it, because the name of that entry tells of the base.
func checkBase(ctx context.Context, session *backend.Session, dn string) error {
	exists, err := session.Exists(dn)
	if err != nil || exists {
		return err
	}
	below, err := session.Search(ctx, backend.SearchRequest{BaseDN: dn, Scope: storage.ScopeSubtree, SizeLimit: 1})
	if len(below) > 0 {
		return nil
	}
	return cmp.Or(err, backend.ErrEntryNotFound)
}

func (h *ldapHandlers) add(conn *server.Connection, req *ldap.AddRequest) *server.OperationResult {
	entry := backend.NewEntry(req.Entry)
	for _, attr := range req.Attributes {
		for _, value := range toStrings(attr.Values) {
			entry.AddAttributeValue(attr.Type, value)
		}
	}
	session := h.backend.As(conn.BindDN())
	return resultFor(session, req.Entry, session.Add(entry))
}

func (h *ldapHandlers) delete(conn *server.Connection, req *ldap.DeleteRequest) *server.OperationResult {
	session := h.backend.As(conn.BindDN())
	return resultFor(session, req.DN, session.Delete(req.DN))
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
	session := h.backend.As(conn.BindDN())
	return resultFor(session, req.Object, session.Modify(req.Object, changes))
}

func (h *ldapHandlers) modifyDN(conn *server.Connection, req *ldap.ModifyDNRequest) *server.OperationResult {
	session := h.backend.As(conn.BindDN())
	err := session.ModifyDN(&backend.ModifyDNRequest{
		DN:           req.Entry,
		NewRDN:       req.NewRDN,
		DeleteOldRDN: req.DeleteOldRDN,
		NewSuperior:  req.NewSuperior,
	})
	missing := req.Entry
	if errors.Is(err, backend.ErrNewSuperiorNotFound) {
		missing = req.NewSuperior
	}
	return resultFor(session, missing, err)
}

func (h *ldapHandlers) compare(conn *server.Connection, req *ldap.CompareRequest) *server.OperationResult {
	session := h.backend.As(conn.BindDN())
	matches, err := session.Compare(req.DN, req.Attribute, string(req.Value))
	switch {
	case err != nil:
		return resultFor(session, req.DN, err)
	case matches:
		return &server.OperationResult{ResultCode: ldap.ResultCompareTrue}
	}
	return &server.OperationResult{ResultCode: ldap.ResultCompareFalse}
}

// persistentSearchView gives a persistent search the same view of the directory
// that the user of the connection has in a normal search.
type persistentSearchView struct {
	backend *backend.ObaBackend
}

func (v persistentSearchView) Watch(req *ldap.SearchRequest, operations []stream.OperationType) (*stream.Subscriber, *server.OperationResult) {
	sub, err := v.backend.Watch(req.BaseObject, storage.Scope(req.Scope), operations...)
	if err != nil {
		code, message := backend.LDAPResult(err)
		return nil, &server.OperationResult{ResultCode: code, DiagnosticMessage: message}
	}
	return sub, nil
}

func (v persistentSearchView) Unwatch(id stream.SubscriberID) { v.backend.Unwatch(id) }

func (v persistentSearchView) Search(ctx context.Context, conn *server.Connection, req *ldap.SearchRequest) *server.SearchResult {
	return (&ldapHandlers{backend: v.backend}).search(ctx, conn, req)
}

func (v persistentSearchView) Show(conn *server.Connection, req *ldap.SearchRequest, stored *storage.Entry) *server.SearchEntry {
	entry := v.backend.As(conn.BindDN()).Show(stored, convertSearchFilter(req.Filter))
	if entry == nil {
		return nil
	}
	return searchEntry(entry, v.backend.Select(req.Attributes...), req.TypesOnly)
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
func searchEntry(entry *backend.Entry, selection *backend.Selection, typesOnly bool) *server.SearchEntry {
	result := &server.SearchEntry{DN: entry.DN}
	for _, selected := range selection.Of(entry) {
		attribute := ldap.Attribute{Type: selected.Name}
		if !typesOnly {
			for _, value := range selected.Values {
				attribute.Values = append(attribute.Values, []byte(value))
			}
		}
		result.Attributes = append(result.Attributes, attribute)
	}
	return result
}
