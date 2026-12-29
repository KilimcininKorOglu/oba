// Package server provides the LDAP server implementation.
package server

import (
	"context"

	"github.com/KilimcininKorOglu/oba/internal/ldap"
)

// LDAPVersion3 is the only protocol version that the server supports.
const LDAPVersion3 = 3

// OperationResult represents the result of an LDAP operation.
type OperationResult struct {
	// ResultCode is the LDAP result code
	ResultCode ldap.ResultCode
	// MatchedDN is the matched DN (for certain error conditions)
	MatchedDN string
	// DiagnosticMessage is an optional diagnostic message
	DiagnosticMessage string
	// Referral names the servers that hold the entry. Only the result code referral
	// has it (RFC 4511, 4.1.10).
	Referral []string
	// PreRead and PostRead are the copies of a changed entry that the client asked
	// for (RFC 4527), else nil.
	PreRead, PostRead *SearchEntry
}

// SearchEntry represents a single search result entry.
type SearchEntry struct {
	// DN is the distinguished name of the entry
	DN string
	// Attributes contains the entry's attributes
	Attributes []ldap.Attribute
}

// SearchResult represents the result of a search operation.
type SearchResult struct {
	// OperationResult contains the result code and messages
	OperationResult
	// Entries contains the search result entries
	Entries []*SearchEntry
	// References holds the URIs of each subtree that another server holds (RFC
	// 4511, 4.5.3).
	References [][]string
	// Pages replaces Entries for a request with Paged. A handler can also give all
	// entries at once.
	Pages Pages
	// Sorted answers a request with Sort. Nil tells the client that the server
	// ignored it.
	Sorted *SortResult

	controls []ldap.Control // Go with the last response.
}

// BindResult represents the result of a bind operation.
type BindResult struct {
	OperationResult
	// User is the DN of the user who tried to log in, and who is logged in after a
	// success. It is empty for an anonymous bind. The name in the request is no
	// proof, because a SASL bind has to ignore it.
	User string
	// SASLCredentials go to the client. Nil sends none, which differs from an
	// empty value (RFC 4513, 5.2.1.3).
	SASLCredentials []byte
}

// BindHandler handles bind requests.
type BindHandler func(conn *Connection, req *ldap.BindRequest) *BindResult

// SearchHandler handles search requests. The context ends when nobody waits for
// the result any more.
type SearchHandler func(ctx context.Context, conn *Connection, req *ldap.SearchRequest) *SearchResult

// AddHandler handles add requests.
type AddHandler func(conn *Connection, req *ldap.AddRequest) *OperationResult

// DeleteHandler handles delete requests.
type DeleteHandler func(conn *Connection, req *ldap.DeleteRequest) *OperationResult

// ModifyHandler handles modify requests.
type ModifyHandler func(conn *Connection, req *ldap.ModifyRequest) *OperationResult

// ModifyDNHandler handles modifydn requests.
type ModifyDNHandler func(conn *Connection, req *ldap.ModifyDNRequest) *OperationResult

// CompareHandler handles compare requests.
type CompareHandler func(conn *Connection, req *ldap.CompareRequest) *OperationResult

// Handler manages operation handlers for the LDAP server.
type Handler struct {
	// bindHandler handles bind requests
	bindHandler BindHandler
	// searchHandler handles search requests
	searchHandler SearchHandler
	// addHandler handles add requests
	addHandler AddHandler
	// deleteHandler handles delete requests
	deleteHandler DeleteHandler
	// modifyHandler handles modify requests
	modifyHandler ModifyHandler
	// modifyDNHandler handles modifydn requests
	modifyDNHandler ModifyDNHandler
	// compareHandler handles compare requests
	compareHandler CompareHandler
	// userCheck tells if a logged-in user may still work, nil for no check
	userCheck UserCheck
	// proxyCheck tells who may work in the name of whom, nil for nobody
	proxyCheck ProxyCheck
	// extended holds the extended operations
	extended *ExtendedDispatcher
}

// Extended returns the extended operations. The root DSE shows them.
func (h *Handler) Extended() *ExtendedDispatcher {
	return h.extended
}

// UserCheck returns nil while the user who logged in as bindDN may work, or else
// the reason why the server ends the connection.
type UserCheck func(bindDN string) *OperationResult

// SetUserCheck sets the check that runs before each operation of a logged-in user.
func (h *Handler) SetUserCheck(check UserCheck) {
	h.userCheck = check
}

// NewHandler creates a new Handler with default handlers.
func NewHandler() *Handler {
	return &Handler{
		bindHandler:     defaultBindHandler,
		searchHandler:   defaultSearchHandler,
		addHandler:      defaultAddHandler,
		deleteHandler:   defaultDeleteHandler,
		modifyHandler:   defaultModifyHandler,
		modifyDNHandler: defaultModifyDNHandler,
		compareHandler:  defaultCompareHandler,
		extended:        NewExtendedDispatcher(),
	}
}

// SetBindHandler sets the bind handler.
func (h *Handler) SetBindHandler(handler BindHandler) {
	h.bindHandler = handler
}

// SetSearchHandler sets the search handler.
func (h *Handler) SetSearchHandler(handler SearchHandler) {
	h.searchHandler = handler
}

// SetAddHandler sets the add handler.
func (h *Handler) SetAddHandler(handler AddHandler) {
	h.addHandler = handler
}

// SetDeleteHandler sets the delete handler.
func (h *Handler) SetDeleteHandler(handler DeleteHandler) {
	h.deleteHandler = handler
}

// SetModifyHandler sets the modify handler.
func (h *Handler) SetModifyHandler(handler ModifyHandler) {
	h.modifyHandler = handler
}

// SetModifyDNHandler sets the modifydn handler.
func (h *Handler) SetModifyDNHandler(handler ModifyDNHandler) {
	h.modifyDNHandler = handler
}

// SetCompareHandler sets the compare handler.
func (h *Handler) SetCompareHandler(handler CompareHandler) {
	h.compareHandler = handler
}

// HandleBind handles a bind request.
func (h *Handler) HandleBind(conn *Connection, req *ldap.BindRequest) *BindResult {
	if h.bindHandler == nil {
		return RefuseBind(ldap.ResultUnwillingToPerform, "bind handler not configured")
	}
	return h.bindHandler(conn, req)
}

// HandleSearch handles a search request.
func (h *Handler) HandleSearch(ctx context.Context, conn *Connection, req *ldap.SearchRequest) *SearchResult {
	if h.searchHandler == nil {
		return &SearchResult{
			ResultCode:        ldap.ResultUnwillingToPerform,
			DiagnosticMessage: "search handler not configured",
		}
	}
	return h.searchHandler(ctx, conn, req)
}

// HandleAdd handles an add request.
func (h *Handler) HandleAdd(conn *Connection, req *ldap.AddRequest) *OperationResult {
	if h.addHandler == nil {
		return &OperationResult{
			ResultCode:        ldap.ResultUnwillingToPerform,
			DiagnosticMessage: "add handler not configured",
		}
	}
	return h.addHandler(conn, req)
}

// HandleDelete handles a delete request.
func (h *Handler) HandleDelete(conn *Connection, req *ldap.DeleteRequest) *OperationResult {
	if h.deleteHandler == nil {
		return &OperationResult{
			ResultCode:        ldap.ResultUnwillingToPerform,
			DiagnosticMessage: "delete handler not configured",
		}
	}
	return h.deleteHandler(conn, req)
}

// HandleModify handles a modify request.
func (h *Handler) HandleModify(conn *Connection, req *ldap.ModifyRequest) *OperationResult {
	if h.modifyHandler == nil {
		return &OperationResult{
			ResultCode:        ldap.ResultUnwillingToPerform,
			DiagnosticMessage: "modify handler not configured",
		}
	}
	return h.modifyHandler(conn, req)
}

// HandleModifyDN handles a modifydn request.
func (h *Handler) HandleModifyDN(conn *Connection, req *ldap.ModifyDNRequest) *OperationResult {
	if h.modifyDNHandler == nil {
		return &OperationResult{
			ResultCode:        ldap.ResultUnwillingToPerform,
			DiagnosticMessage: "modifydn handler not configured",
		}
	}
	return h.modifyDNHandler(conn, req)
}

// HandleCompare handles a compare request.
func (h *Handler) HandleCompare(conn *Connection, req *ldap.CompareRequest) *OperationResult {
	if h.compareHandler == nil {
		return &OperationResult{
			ResultCode:        ldap.ResultUnwillingToPerform,
			DiagnosticMessage: "compare handler not configured",
		}
	}
	return h.compareHandler(conn, req)
}

// Default handlers that return "unwilling to perform"

func defaultBindHandler(_ *Connection, req *ldap.BindRequest) *BindResult {
	// Allow anonymous binds by default
	if req.IsAnonymous() {
		return &BindResult{OperationResult: OperationResult{ResultCode: ldap.ResultSuccess}}
	}
	return RefuseBind(ldap.ResultInvalidCredentials, "authentication not configured")
}

// RefuseBind returns the result of a bind that logs nobody in.
func RefuseBind(code ldap.ResultCode, message string) *BindResult {
	return &BindResult{OperationResult: OperationResult{ResultCode: code, DiagnosticMessage: message}}
}

func defaultSearchHandler(_ context.Context, _ *Connection, _ *ldap.SearchRequest) *SearchResult {
	return &SearchResult{
		ResultCode:        ldap.ResultUnwillingToPerform,
		DiagnosticMessage: "search not implemented",
	}
}

func defaultAddHandler(_ *Connection, _ *ldap.AddRequest) *OperationResult {
	return &OperationResult{
		ResultCode:        ldap.ResultUnwillingToPerform,
		DiagnosticMessage: "add not implemented",
	}
}

func defaultDeleteHandler(_ *Connection, _ *ldap.DeleteRequest) *OperationResult {
	return &OperationResult{
		ResultCode:        ldap.ResultUnwillingToPerform,
		DiagnosticMessage: "delete not implemented",
	}
}

func defaultModifyHandler(_ *Connection, _ *ldap.ModifyRequest) *OperationResult {
	return &OperationResult{
		ResultCode:        ldap.ResultUnwillingToPerform,
		DiagnosticMessage: "modify not implemented",
	}
}

func defaultModifyDNHandler(_ *Connection, _ *ldap.ModifyDNRequest) *OperationResult {
	return &OperationResult{
		ResultCode:        ldap.ResultUnwillingToPerform,
		DiagnosticMessage: "modifydn not implemented",
	}
}

func defaultCompareHandler(_ *Connection, _ *ldap.CompareRequest) *OperationResult {
	return &OperationResult{
		ResultCode:        ldap.ResultUnwillingToPerform,
		DiagnosticMessage: "compare not implemented",
	}
}
