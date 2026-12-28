// Package server provides the LDAP server implementation.
package server

import (
	"strings"

	"github.com/KilimcininKorOglu/oba/internal/acl"
	"github.com/KilimcininKorOglu/oba/internal/ldap"
)

// DeleteBackend defines the interface for the directory backend used by delete operations.
// It extends the basic Backend interface with delete-specific methods.
type DeleteBackend interface {
	Backend
	// DeleteEntry deletes an entry by its DN.
	// Returns an error if the entry does not exist or has children.
	DeleteEntry(dn string) error
	// HasChildren returns true if the entry has child entries.
	HasChildren(dn string) (bool, error)
}

// DeleteConfig holds configuration for the delete handler.
type DeleteConfig struct {
	// Backend is the directory backend for entry operations.
	Backend DeleteBackend
	// ACLEvaluator is the ACL evaluator for access control checks.
	// If nil, no ACL checks are performed.
	ACLEvaluator *acl.Evaluator
}

// NewDeleteConfig creates a new DeleteConfig with default settings.
func NewDeleteConfig() *DeleteConfig {
	return &DeleteConfig{}
}

// DeleteHandlerImpl implements the delete operation handler.
type DeleteHandlerImpl struct {
	config *DeleteConfig
}

// NewDeleteHandler creates a new delete handler with the given configuration.
func NewDeleteHandler(config *DeleteConfig) *DeleteHandlerImpl {
	if config == nil {
		config = NewDeleteConfig()
	}
	return &DeleteHandlerImpl{
		config: config,
	}
}

// Handle processes a delete request and returns the result.
// It implements the DeleteHandler function signature.
func (h *DeleteHandlerImpl) Handle(conn *Connection, req *ldap.DeleteRequest) *OperationResult {
	if err := req.Validate(); err != nil {
		return deleteResult(ldap.ResultProtocolError, err.Error())
	}
	if h.config.Backend == nil {
		return deleteResult(ldap.ResultOperationsError, "backend not configured")
	}

	dn := normalizeDNForDelete(req.DN)
	if h.config.ACLEvaluator != nil && !h.config.ACLEvaluator.CanDelete(boundDN(conn), dn) {
		return deleteResult(ldap.ResultInsufficientAccessRights, "insufficient access rights")
	}

	if refusal := h.checkLeaf(dn); refusal != nil {
		return refusal
	}
	if err := h.config.Backend.DeleteEntry(dn); err != nil {
		if strings.Contains(err.Error(), "not found") {
			return deleteResult(ldap.ResultNoSuchObject, "entry does not exist")
		}
		return deleteResult(ldap.ResultOperationsError, "failed to delete entry: "+err.Error())
	}
	return deleteResult(ldap.ResultSuccess, "")
}

// checkLeaf returns a refusal unless the entry exists and has no children. LDAP
// does not allow the delete of an entry with children.
func (h *DeleteHandlerImpl) checkLeaf(dn string) *OperationResult {
	entry, err := h.config.Backend.GetEntry(dn)
	if err != nil {
		return deleteResult(ldap.ResultOperationsError, "internal error during delete")
	}
	if entry == nil {
		return deleteResult(ldap.ResultNoSuchObject, "entry does not exist")
	}

	hasChildren, err := h.config.Backend.HasChildren(dn)
	if err != nil {
		return deleteResult(ldap.ResultOperationsError, "internal error checking children")
	}
	if hasChildren {
		return deleteResult(ldap.ResultNotAllowedOnNonLeaf, "entry has subordinate entries")
	}
	return nil
}

func deleteResult(code ldap.ResultCode, message string) *OperationResult {
	return &OperationResult{ResultCode: code, DiagnosticMessage: message}
}

// normalizeDNForDelete normalizes a DN for consistent comparison.
// It converts to lowercase and trims whitespace.
func normalizeDNForDelete(dn string) string {
	return strings.ToLower(strings.TrimSpace(dn))
}

// CreateDeleteHandler creates a DeleteHandler function from a DeleteHandlerImpl.
// This allows the DeleteHandlerImpl to be used with the Handler's SetDeleteHandler method.
func CreateDeleteHandler(impl *DeleteHandlerImpl) DeleteHandler {
	return func(conn *Connection, req *ldap.DeleteRequest) *OperationResult {
		return impl.Handle(conn, req)
	}
}
