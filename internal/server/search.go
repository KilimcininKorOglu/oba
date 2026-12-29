// Package server provides the LDAP server implementation.
package server

import (
	"context"

	"github.com/KilimcininKorOglu/oba/internal/acl"
	"github.com/KilimcininKorOglu/oba/internal/ldap"
	"github.com/KilimcininKorOglu/oba/internal/storage"
)

// SearchBackend defines the interface for search operations.
// It extends the basic Backend interface with search capabilities.
type SearchBackend interface {
	Backend
	// SearchByDN searches for entries by DN with the given scope.
	// Returns an iterator over matching entries.
	SearchByDN(baseDN string, scope storage.Scope) storage.Iterator
}

// SearchConfig holds configuration for the search handler.
type SearchConfig struct {
	// Backend is the directory backend for entry lookups.
	Backend Backend
	// SearchBackend is the directory backend for search operations.
	// If nil, Backend is used (if it implements SearchBackend).
	SearchBackend SearchBackend
	// MaxSizeLimit is the maximum number of entries to return (0 = unlimited).
	MaxSizeLimit int
	// MaxTimeLimit is the maximum time limit in seconds (0 = unlimited).
	MaxTimeLimit int
	// DefaultSizeLimit is the default size limit if client doesn't specify one.
	DefaultSizeLimit int
	// DefaultTimeLimit is the default time limit if client doesn't specify one.
	DefaultTimeLimit int
	// ACLEvaluator is the ACL evaluator for access control checks.
	// If nil, no ACL checks are performed.
	ACLEvaluator *acl.Evaluator
}

// NewSearchConfig creates a new SearchConfig with default settings.
func NewSearchConfig() *SearchConfig {
	return &SearchConfig{
		MaxSizeLimit:     1000,
		MaxTimeLimit:     60,
		DefaultSizeLimit: 100,
		DefaultTimeLimit: 30,
	}
}

// SearchHandlerImpl implements the search operation handler.
type SearchHandlerImpl struct {
	config           *SearchConfig
	oneLevelSearcher *OneLevelSearcher
	subtreeSearcher  *SubtreeSearcher
}

// NewSearchHandler creates a new search handler with the given configuration.
func NewSearchHandler(config *SearchConfig) *SearchHandlerImpl {
	if config == nil {
		config = NewSearchConfig()
	}
	handler := &SearchHandlerImpl{config: config}

	// Initialize searchers if SearchBackend is available
	if config.SearchBackend != nil {
		handler.oneLevelSearcher = NewOneLevelSearcher(config.SearchBackend)
		handler.subtreeSearcher = NewSubtreeSearcher(config.SearchBackend)
	} else if sb, ok := config.Backend.(SearchBackend); ok {
		handler.oneLevelSearcher = NewOneLevelSearcher(sb)
		handler.subtreeSearcher = NewSubtreeSearcher(sb)
	}

	return handler
}

// Handle processes a search request and returns the result.
// It implements the SearchHandler function signature.
func (h *SearchHandlerImpl) Handle(conn *Connection, req *ldap.SearchRequest) *SearchResult {
	if err := h.validateRequest(req); err != nil {
		return searchError(ldap.ResultProtocolError, err.Error())
	}
	if h.config.Backend == nil {
		return searchError(ldap.ResultOperationsError, "backend not configured")
	}
	if h.config.ACLEvaluator == nil {
		return h.search(req)
	}

	bindDN := boundDN(conn)
	if !h.config.ACLEvaluator.CanSearch(bindDN, req.BaseObject) {
		return searchError(ldap.ResultInsufficientAccessRights, "insufficient access rights")
	}
	result := h.search(req)
	result.Entries = h.filterEntriesByACL(bindDN, result.Entries)
	return result
}

// boundDN returns the DN of the authenticated user. A nil connection is
// anonymous.
func boundDN(conn *Connection) string {
	if conn == nil {
		return ""
	}
	return conn.BindDN()
}

// search runs the search for the scope of the request.
func (h *SearchHandlerImpl) search(req *ldap.SearchRequest) *SearchResult {
	switch req.Scope {
	case ldap.ScopeBaseObject:
		return NewBaseSearcher(h.config.Backend).Search(req)
	case ldap.ScopeSingleLevel:
		if h.oneLevelSearcher == nil {
			return searchError(ldap.ResultUnwillingToPerform, "single level search not configured")
		}
		return h.oneLevelSearcher.Search(req, h.config)
	case ldap.ScopeWholeSubtree:
		if h.subtreeSearcher == nil {
			return searchError(ldap.ResultUnwillingToPerform, "subtree search not configured")
		}
		return h.subtreeSearcher.Search(req, h.config)
	default:
		return searchError(ldap.ResultProtocolError, "invalid search scope")
	}
}

// validateRequest validates the search request parameters.
func (h *SearchHandlerImpl) validateRequest(req *ldap.SearchRequest) error {
	// Base DN can be empty (root DSE search)
	// Scope is validated by the parser
	if req.SizeLimit < 0 || req.TimeLimit < 0 {
		return ldap.ErrInvalidSearchScope
	}
	return nil
}

// CreateSearchHandler creates a SearchHandler function from a SearchHandlerImpl.
// This allows the SearchHandlerImpl to be used with the Handler's SetSearchHandler method.
func CreateSearchHandler(impl *SearchHandlerImpl) SearchHandler {
	return func(_ context.Context, conn *Connection, req *ldap.SearchRequest) *SearchResult {
		return impl.Handle(conn, req)
	}
}

// filterEntriesByACL removes the entries that the user cannot read and the
// attributes that the user cannot read in the other entries.
func (h *SearchHandlerImpl) filterEntriesByACL(bindDN string, entries []*SearchEntry) []*SearchEntry {
	filtered := make([]*SearchEntry, 0, len(entries))
	for _, entry := range entries {
		if h.config.ACLEvaluator.CanRead(bindDN, entry.DN) {
			filtered = append(filtered, h.filterEntryAttributes(bindDN, entry))
		}
	}
	return filtered
}

// filterEntryAttributes filters attributes in a search entry based on read permissions.
func (h *SearchHandlerImpl) filterEntryAttributes(bindDN string, entry *SearchEntry) *SearchEntry {
	// Create access context for attribute filtering
	ctx := &acl.AccessContext{
		BindDN:    bindDN,
		TargetDN:  entry.DN,
		Operation: acl.Read,
	}

	filteredAttrs := make([]ldap.Attribute, 0, len(entry.Attributes))
	for _, attr := range entry.Attributes {
		if h.config.ACLEvaluator.CheckAttributeAccess(ctx, attr.Type) {
			filteredAttrs = append(filteredAttrs, attr)
		}
	}

	return &SearchEntry{
		DN:         entry.DN,
		Attributes: filteredAttrs,
	}
}
