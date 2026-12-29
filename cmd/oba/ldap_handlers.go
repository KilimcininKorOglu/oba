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
	// allOperationalOID is the feature of RFC 3673: "+" asks for all operational
	// attributes.
	allOperationalOID = "1.3.6.1.4.1.4203.1.5.1"

	// trueFalseFiltersOID is the feature of RFC 4526: AND and OR without a filter.
	trueFalseFiltersOID = "1.3.6.1.4.1.4203.1.5.3"

	// The features of RFC 3866, 4: attributes with language tags, and searches for
	// a range of tags.
	languageTagsOID   = "1.3.6.1.4.1.4203.1.5.4"
	languageRangesOID = "1.3.6.1.4.1.4203.1.5.5"

	// incrementOID is the feature of RFC 4525: a modify adds a number to values.
	incrementOID = "1.3.6.1.1.14"

	// classAttributesOID is the feature of RFC 4529: "@person" asks for the
	// attributes of a class.
	classAttributesOID = "1.3.6.1.4.1.4203.1.5.2"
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
		WithSupportedControls(server.SupportedControls()...).
		WithSupportedFeatures(allOperationalOID, trueFalseFiltersOID, languageTagsOID, languageRangesOID, incrementOID, classAttributesOID))

	h.SetUserCheck(handlers.checkUser)
	h.SetBindHandler(handlers.bind)
	h.SetSearchHandler(func(ctx context.Context, conn *server.Connection, req *ldap.SearchRequest) *server.SearchResult {
		order, sorted, refusal := handlers.order(req.Sort)
		if refusal != nil {
			return refusal
		}
		var result *server.SearchResult
		if req.BaseObject == "" {
			result = handlers.searchRoot(ctx, conn, req, order, rootDSE.GetSearchEntry(saslMechanisms(conn)...))
		} else {
			result = handlers.search(ctx, conn, req, order)
		}
		result.Sorted = sorted
		return result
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

// searchRoot answers a search with an empty base. Its entry is the root DSE, so an
// assertion is about that one.
func (h *ldapHandlers) searchRoot(ctx context.Context, conn *server.Connection, req *ldap.SearchRequest, order *backend.Order, rootDSE *server.SearchEntry) *server.SearchResult {
	entry := backend.NewEntry(rootDSE.DN)
	for _, attribute := range rootDSE.Attributes {
		entry.SetAttribute(attribute.Type, toStrings(attribute.Values)...)
	}
	if !h.backend.Matches(entry, convertSearchFilter(req.Options.Assertion)) {
		return &server.SearchResult{OperationResult: *operationResult(backend.ErrAssertionFailed)}
	}
	if server.IsRootDSESearch(req) {
		return h.searchRootDSE(entry, req)
	}
	req.Options.Assertion = nil // It is true.
	return h.search(ctx, conn, req, order)
}

// searchRootDSE answers a search of the root DSE by the same filter and attribute
// rules as for each other entry. No access rule applies to it, because clients
// read it before a login (RFC 4512, 5.1).
func (h *ldapHandlers) searchRootDSE(entry *backend.Entry, req *ldap.SearchRequest) *server.SearchResult {
	result := &server.SearchResult{OperationResult: *operationResult(nil)}
	if h.backend.Matches(entry, convertSearchFilter(req.Filter)) {
		result.Entries = []*server.SearchEntry{searchEntry(entry, h.backend.Select(req.Attributes...), req.TypesOnly)}
	}
	return result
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
	session := openSession(h.backend, conn, ldap.Options{})
	generated, err := session.ChangePassword(dn, optional(change.OldPassword), optional(change.NewPassword))
	if err != nil {
		return &server.ExtendedResponse{Result: *operationResult(err)}, nil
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
	result := &server.OperationResult{ResultCode: code, DiagnosticMessage: message}
	if referral, ok := errors.AsType[*backend.ReferralError](err); ok {
		result.Referral = referral.URIs("")
	}
	return result
}

// sessions is the part of a backend that opens sessions.
type sessions interface {
	As(bindDN string) *backend.Session
}

// openSession returns the session for an operation of the connected user.
func openSession(b sessions, conn *server.Connection, options ldap.Options) *backend.Session {
	return sessionOf(b, conn.BindDN(), options)
}

func sessionOf(b sessions, user string, options ldap.Options) *backend.Session {
	session := b.As(user).WithExtras(backend.Extras{
		Assertion: convertSearchFilter(options.Assertion),
		Before:    copyRequest(options.PreRead),
		After:     copyRequest(options.PostRead),
	})
	if options.ManageDSA {
		return session
	}
	return session.WithReferrals()
}

func copyRequest(wanted *ldap.AttributeSelection) backend.CopyRequest {
	if wanted == nil {
		return backend.CopyRequest{}
	}
	return backend.CopyRequest{Wanted: true, Attributes: *wanted}
}

// changeResult is resultFor with the copies of the entry that the client asked for.
func (h *ldapHandlers) changeResult(session *backend.Session, options ldap.Options, dn string, err error) *server.OperationResult {
	result, copies := resultFor(session, dn, err), session.Copies()
	if copies.Before != nil && options.PreRead != nil {
		result.PreRead = searchEntry(copies.Before, h.backend.Select(*options.PreRead...), false)
	}
	if copies.After != nil && options.PostRead != nil {
		result.PostRead = searchEntry(copies.After, h.backend.Select(*options.PostRead...), false)
	}
	return result
}

// resultFor returns the LDAP result of an operation on dn. When the entry is
// missing, it names the nearest entry above dn that the user may find.
func resultFor(session *backend.Session, dn string, err error) *server.OperationResult {
	result := operationResult(err)
	if alias, ok := errors.AsType[*backend.AliasError](err); ok {
		result.MatchedDN = alias.DN // RFC 4511, 4.1.9: the last entry on the way.
	}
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

// order returns the wanted order of a result and what to tell the client about
// it. RFC 2891, 2: when the server cannot sort, a critical control refuses the
// search, and any other one gives an unsorted result.
func (h *ldapHandlers) order(sort *ldap.Sort) (*backend.Order, *server.SortResult, *server.SearchResult) {
	if sort == nil {
		return nil, nil, nil
	}
	order, err := h.backend.OrderBy(sort.Keys)
	if err == nil {
		return order, &server.SortResult{Code: ldap.ResultSuccess}, nil
	}
	sorted := &server.SortResult{Code: err.Code, Attribute: err.Attribute}
	if !sort.Critical {
		return nil, sorted, nil
	}
	return nil, sorted, &server.SearchResult{
		OperationResult: server.OperationResult{ResultCode: ldap.ResultUnavailableCriticalExtension, DiagnosticMessage: err.Error()},
		Sorted:          sorted,
	}
}

func (h *ldapHandlers) search(ctx context.Context, conn *server.Connection, req *ldap.SearchRequest, order *backend.Order) *server.SearchResult {
	session := openSession(h.backend, conn, req.Options)
	base, refused := findBase(ctx, session, req)
	if refused != nil {
		return &server.SearchResult{OperationResult: *refused}
	}
	var references [][]string
	request := backend.SearchRequest{
		BaseDN:        base.DN,
		Scope:         storage.Scope(req.Scope),
		Filter:        convertSearchFilter(req.Filter),
		SizeLimit:     req.SizeLimit,
		TimeLimit:     time.Duration(req.TimeLimit) * time.Second,
		Order:         order,
		FollowAliases: req.DerefAliases == ldap.DerefInSearching || req.DerefAliases == ldap.DerefAlways,
		Refer:         func(uris []string) { references = append(references, uris) },
	}
	var result *server.SearchResult
	if req.Paged {
		result = h.searchPages(ctx, session, conn.BindDN(), request, req)
	} else {
		entries, err := session.Search(ctx, request)
		result = h.searchResult(session, req, entries, err)
	}
	result.References = references
	if result.ResultCode == ldap.ResultSuccess && result.Pages == nil && len(result.Entries)+len(references) == 0 {
		result.OperationResult = *resultFor(session, req.BaseObject, checkBase(ctx, session, base))
	}
	return result
}

// scopeWords are the names of the scopes in an LDAP URL (RFC 4516, 2).
var scopeWords = map[ldap.SearchScope]string{
	ldap.ScopeBaseObject: "base", ldap.ScopeSingleLevel: "one", ldap.ScopeWholeSubtree: "sub",
}

// findBase finds the base of a search and puts it into the request, without its
// aliases when the client asks for that. It returns the result when there is
// nothing to search.
func findBase(ctx context.Context, session *backend.Session, req *ldap.SearchRequest) (backend.SearchBase, *server.OperationResult) {
	follow := req.DerefAliases == ldap.DerefFindingBaseObj || req.DerefAliases == ldap.DerefAlways
	base, err := session.FindBase(req.BaseObject, follow)
	if base.DN != "" {
		req.BaseObject = base.DN
	}
	if err == nil {
		err = assertBase(ctx, session, req, base)
	}
	if err == nil {
		return base, nil
	}
	refused := resultFor(session, req.BaseObject, err)
	if referral, ok := errors.AsType[*backend.ReferralError](err); ok {
		refused.Referral = referral.URIs(scopeWords[req.Scope])
	}
	return base, refused
}

// assertBase checks the assertion of a search against its base (RFC 4528, 3). A
// base that the user may not find is missing, or it has no true assertion when the
// user may find an entry below it.
func assertBase(ctx context.Context, session *backend.Session, req *ldap.SearchRequest, base backend.SearchBase) error {
	if req.Options.Assertion == nil {
		return nil
	}
	found := false
	var err error
	if base.DN != "" {
		found, err = session.AssertOn(base.DN)
	}
	if found || err != nil {
		return err
	}
	return cmp.Or(checkBase(ctx, session, base), backend.ErrAssertionFailed)
}

// searchResult makes the result of a search. A search that ends at a limit has
// entries and an error.
func (h *ldapHandlers) searchResult(session *backend.Session, req *ldap.SearchRequest, entries []*backend.Entry, err error) *server.SearchResult {
	result := &server.SearchResult{OperationResult: *resultFor(session, req.BaseObject, err)}
	selection := h.backend.Select(req.Attributes...)
	for _, entry := range entries {
		result.Entries = append(result.Entries, searchEntry(entry, selection, req.TypesOnly))
	}
	return result
}

// searchPages begins a search whose result the client reads in pages.
func (h *ldapHandlers) searchPages(ctx context.Context, session *backend.Session, user string, request backend.SearchRequest, req *ldap.SearchRequest) *server.SearchResult {
	found, err := session.Find(ctx, request)
	if err != nil || found.Size() == 0 {
		return h.searchResult(session, req, nil, err)
	}
	return &server.SearchResult{Pages: &searchPages{handlers: h, user: user, req: req, found: found}}
}

// searchPages gives the pages of a search. Each page follows the rights and the
// account state that the user has at that time.
type searchPages struct {
	handlers *ldapHandlers
	user     string
	req      *ldap.SearchRequest
	found    *backend.ResultSet
}

// Size implements server.Pages.
func (p *searchPages) Size() int { return p.found.Size() }

// Next implements server.Pages.
func (p *searchPages) Next(ctx context.Context, size int) (*server.SearchResult, bool) {
	session := sessionOf(p.handlers.backend, p.user, p.req.Options)
	entries, more, err := p.found.Next(ctx, session, size)
	return p.handlers.searchResult(session, p.req, entries, err), more
}

// checkBase returns the error for a search base that is missing. A base that the
// user may not find gives the same answer, unless the user may find an entry below
// it, because the name of that entry tells of the base.
func checkBase(ctx context.Context, session *backend.Session, base backend.SearchBase) error {
	if base.DN == "" { // The root of the tree is always there.
		return nil
	}
	exists, err := session.Exists(base.DN)
	if err != nil || exists {
		return err
	}
	below, err := session.Search(ctx, backend.SearchRequest{BaseDN: base.DN, Scope: storage.ScopeSubtree, SizeLimit: 1})
	if len(below) > 0 {
		return nil
	}
	return cmp.Or(err, session.MissingBase(base))
}

func (h *ldapHandlers) add(conn *server.Connection, req *ldap.AddRequest) *server.OperationResult {
	entry := backend.NewEntry(req.Entry)
	for _, attr := range req.Attributes {
		for _, value := range toStrings(attr.Values) {
			entry.AddAttributeValue(attr.Type, value)
		}
	}
	session := openSession(h.backend, conn, req.Options)
	return h.changeResult(session, req.Options, req.Entry, session.Add(entry))
}

func (h *ldapHandlers) delete(conn *server.Connection, req *ldap.DeleteRequest) *server.OperationResult {
	session := openSession(h.backend, conn, req.Options)
	return h.changeResult(session, req.Options, req.DN, session.Delete(req.DN))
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
	session := openSession(h.backend, conn, req.Options)
	return h.changeResult(session, req.Options, req.Object, session.Modify(req.Object, changes))
}

func (h *ldapHandlers) modifyDN(conn *server.Connection, req *ldap.ModifyDNRequest) *server.OperationResult {
	session := openSession(h.backend, conn, req.Options)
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
	return h.changeResult(session, req.Options, missing, err)
}

func (h *ldapHandlers) compare(conn *server.Connection, req *ldap.CompareRequest) *server.OperationResult {
	session := openSession(h.backend, conn, req.Options)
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

func (v persistentSearchView) Watch(conn *server.Connection, req *ldap.SearchRequest, operations []stream.OperationType) (*stream.Subscriber, *server.OperationResult) {
	if _, refused := findBase(context.Background(), openSession(v.backend, conn, req.Options), req); refused != nil {
		return nil, refused
	}
	sub, err := v.backend.Watch(req.BaseObject, storage.Scope(req.Scope), operations...)
	if err != nil {
		return nil, operationResult(err)
	}
	return sub, nil
}

func (v persistentSearchView) Unwatch(id stream.SubscriberID) { v.backend.Unwatch(id) }

func (v persistentSearchView) Search(ctx context.Context, conn *server.Connection, req *ldap.SearchRequest) *server.SearchResult {
	return (&ldapHandlers{backend: v.backend}).search(ctx, conn, req, nil)
}

func (v persistentSearchView) Show(conn *server.Connection, req *ldap.SearchRequest, stored *storage.Entry) *server.SearchEntry {
	entry := openSession(v.backend, conn, req.Options).Show(stored, convertSearchFilter(req.Filter))
	if entry == nil {
		return nil
	}
	return searchEntry(entry, v.backend.Select(req.Attributes...), req.TypesOnly)
}

func (v persistentSearchView) CanFind(conn *server.Connection, req *ldap.SearchRequest, dn string) bool {
	return openSession(v.backend, conn, req.Options).CanFind(dn)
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
	if m := sf.ExtensibleMatch; m != nil {
		return filter.NewExtensibleFilter(m.Type, m.MatchingRule, m.DNAttributes, m.MatchValue)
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
