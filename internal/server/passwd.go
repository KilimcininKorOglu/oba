// Package server provides the LDAP server implementation.
package server

import (
	"crypto/rand"
	"strings"

	"github.com/KilimcininKorOglu/oba/internal/ber"
	"github.com/KilimcininKorOglu/oba/internal/ldap"
	"github.com/KilimcininKorOglu/oba/internal/password"
)

// PasswordModifyOID is the OID for the Password Modify extended operation.
// Per RFC 3062: "LDAP Password Modify Extended Operation"
const PasswordModifyOID = "1.3.6.1.4.1.4203.1.11.1"

// PasswordModifyRequest represents a Password Modify extended request.
// Per RFC 3062:
// PasswdModifyRequestValue ::= SEQUENCE {
//
//	userIdentity    [0]  OCTET STRING OPTIONAL
//	oldPasswd       [1]  OCTET STRING OPTIONAL
//	newPasswd       [2]  OCTET STRING OPTIONAL
//
// }
type PasswordModifyRequest struct {
	// UserIdentity is the DN of the user whose password is being modified.
	// If empty, the bound user's password is modified.
	UserIdentity []byte
	// OldPassword is the current password (optional).
	// Required when a user changes their own password.
	OldPassword []byte
	// NewPassword is the new password (optional).
	// If empty, the server generates a password.
	NewPassword []byte
}

// PasswordModifyResponse represents a Password Modify extended response.
// Per RFC 3062:
// PasswdModifyResponseValue ::= SEQUENCE {
//
//	genPasswd       [0]     OCTET STRING OPTIONAL
//
// }
type PasswordModifyResponse struct {
	// GenPassword is the server-generated password (if requested).
	GenPassword []byte
}

// PasswordBackend defines the interface for password operations.
// This interface is used by the PasswordModifyHandler to interact with the backend.
type PasswordBackend interface {
	// GetEntry retrieves an entry by its DN.
	GetEntry(dn string) (*Entry, error)
	// SetPassword sets the password for the given DN.
	SetPassword(dn string, password []byte) error
	// VerifyPassword verifies the password for the given DN.
	VerifyPassword(dn string, password string) error
}

// Entry represents a directory entry for password operations.
type Entry struct {
	// DN is the distinguished name of the entry.
	DN string
	// Password is the hashed password.
	Password string
}

// PasswordModifyConfig holds configuration for the password modify handler.
type PasswordModifyConfig struct {
	// Backend is the password backend for entry lookups and password updates.
	Backend PasswordBackend
	// PolicyManager is the password policy manager.
	PolicyManager *password.Manager
	// AdminDNs is a list of DNs that have admin privileges.
	AdminDNs []string
	// DefaultScheme is the default password hashing scheme.
	DefaultScheme string
	// RequireTLS requires TLS for password modifications.
	RequireTLS bool
}

// NewPasswordModifyConfig creates a new PasswordModifyConfig with default settings.
func NewPasswordModifyConfig() *PasswordModifyConfig {
	return &PasswordModifyConfig{
		PolicyManager: password.NewManager(nil),
		AdminDNs:      []string{},
		DefaultScheme: SchemeSSHA256,
		RequireTLS:    false,
	}
}

// PasswordModifyHandler implements the Password Modify extended operation.
// This operation allows users to change their own passwords or administrators
// to reset passwords for other users.
type PasswordModifyHandler struct {
	config *PasswordModifyConfig
}

// NewPasswordModifyHandler creates a new PasswordModifyHandler.
func NewPasswordModifyHandler(config *PasswordModifyConfig) *PasswordModifyHandler {
	if config == nil {
		config = NewPasswordModifyConfig()
	}
	return &PasswordModifyHandler{
		config: config,
	}
}

// OID returns the object identifier for the Password Modify extended operation.
func (h *PasswordModifyHandler) OID() string {
	return PasswordModifyOID
}

// Handle processes the Password Modify extended request and returns a response.
func (h *PasswordModifyHandler) Handle(conn *Connection, req *ExtendedRequest) (*ExtendedResponse, error) {
	if h.config.RequireTLS && !conn.IsTLS() {
		return refuseExtended(ldap.ResultConfidentialityRequired, "TLS required for password modification"), nil
	}

	pmReq, err := parsePasswordModifyRequest(req.Value)
	if err != nil {
		return refuseExtended(ldap.ResultProtocolError, "invalid password modify request: "+err.Error()), nil
	}

	targetDN := conn.BindDN()
	if len(pmReq.UserIdentity) > 0 {
		targetDN = string(pmReq.UserIdentity)
	}
	if refusal := h.authorize(conn.BindDN(), targetDN, pmReq.OldPassword); refusal != nil {
		return refusal, nil
	}

	// Generate password if not provided
	newPassword := pmReq.NewPassword
	var genPassword []byte
	if len(newPassword) == 0 {
		if genPassword, err = generateSecurePassword(16); err != nil {
			return nil, err
		}
		newPassword = genPassword
	}
	if refusal := h.setPassword(targetDN, newPassword); refusal != nil {
		return refusal, nil
	}

	return &ExtendedResponse{
		Result: OperationResult{
			ResultCode: ldap.ResultSuccess,
		},
		Value: encodePasswordModifyResponse(&PasswordModifyResponse{GenPassword: genPassword}),
	}, nil
}

func refuseExtended(code ldap.ResultCode, message string) *ExtendedResponse {
	return &ExtendedResponse{Result: OperationResult{ResultCode: code, DiagnosticMessage: message}}
}

// authorize returns a refusal unless the bound user may change the password of
// the target. Users change their own password with the old one. Admins change
// every password, and the old one is checked when they send it.
func (h *PasswordModifyHandler) authorize(bindDN, targetDN string, oldPassword []byte) *ExtendedResponse {
	if targetDN == "" {
		return refuseExtended(ldap.ResultUnwillingToPerform, "cannot modify password: no target user specified")
	}

	isAdmin := h.isAdmin(bindDN)
	if !isAdmin && normalizeDNForCompare(targetDN) != normalizeDNForCompare(bindDN) {
		return refuseExtended(ldap.ResultInsufficientAccessRights, "cannot modify other user's password")
	}

	if len(oldPassword) == 0 {
		if isAdmin {
			return nil
		}
		return refuseExtended(ldap.ResultUnwillingToPerform, "old password required for self-service password change")
	}
	if h.config.Backend != nil && h.config.Backend.VerifyPassword(targetDN, string(oldPassword)) != nil {
		return refuseExtended(ldap.ResultInvalidCredentials, "old password is incorrect")
	}
	return nil
}

// setPassword stores the password, or returns a refusal when the policy or the
// backend does not accept it.
func (h *PasswordModifyHandler) setPassword(targetDN string, newPassword []byte) *ExtendedResponse {
	if h.config.PolicyManager != nil {
		policy := h.config.PolicyManager.GetPolicy(targetDN)
		if err := policy.Validate(string(newPassword)); err != nil {
			return refuseExtended(ldap.ResultConstraintViolation, err.Error())
		}
	}
	if h.config.Backend != nil {
		if err := h.config.Backend.SetPassword(targetDN, newPassword); err != nil {
			return refuseExtended(ldap.ResultOperationsError, "failed to update password: "+err.Error())
		}
	}
	return nil
}

// isAdmin checks if the given DN has admin privileges.
func (h *PasswordModifyHandler) isAdmin(dn string) bool {
	if dn == "" {
		return false
	}

	normalizedDN := normalizeDNForCompare(dn)
	for _, adminDN := range h.config.AdminDNs {
		if normalizeDNForCompare(adminDN) == normalizedDN {
			return true
		}
	}
	return false
}

// parsePasswordModifyRequest parses a Password Modify request from BER-encoded data.
func parsePasswordModifyRequest(data []byte) (*PasswordModifyRequest, error) {
	req := &PasswordModifyRequest{}

	// Empty request is valid (modify bound user's password, server generates new password)
	if len(data) == 0 {
		return req, nil
	}

	decoder := ber.NewBERDecoder(data)

	// Read the SEQUENCE
	_, err := decoder.ExpectSequence()
	if err != nil {
		return nil, err
	}

	// The context tag tells which optional field comes next
	fields := map[int]*[]byte{0: &req.UserIdentity, 1: &req.OldPassword, 2: &req.NewPassword}
	for decoder.Remaining() > 0 {
		class, _, number, err := decoder.PeekTag()
		if err != nil {
			return nil, err
		}
		if class != ber.ClassContextSpecific {
			break
		}

		field, known := fields[number]
		if !known {
			if err := decoder.Skip(); err != nil {
				return nil, err
			}
			continue
		}
		if _, _, *field, err = decoder.ReadTaggedValue(); err != nil {
			return nil, err
		}
	}

	return req, nil
}

// encodePasswordModifyResponse encodes a Password Modify response to BER format.
func encodePasswordModifyResponse(resp *PasswordModifyResponse) []byte {
	// If no generated password, return empty response
	if len(resp.GenPassword) == 0 {
		return nil
	}

	encoder := ber.NewBEREncoder(64)

	// Write SEQUENCE
	seqPos := encoder.BeginSequence()

	// Write genPasswd [0] OCTET STRING OPTIONAL
	if len(resp.GenPassword) > 0 {
		if err := encoder.WriteTaggedValue(0, false, resp.GenPassword); err != nil {
			return nil
		}
	}

	if err := encoder.EndSequence(seqPos); err != nil {
		return nil
	}

	return encoder.Bytes()
}

// generateSecurePassword generates a cryptographically secure random password.
func generateSecurePassword(length int) ([]byte, error) {
	const charset = "abcdefghijklmnopqrstuvwxyzABCDEFGHIJKLMNOPQRSTUVWXYZ0123456789!@#$%^&*"

	password := make([]byte, length)
	if _, err := rand.Read(password); err != nil {
		return nil, err
	}
	for i, b := range password {
		password[i] = charset[int(b)%len(charset)]
	}
	return password, nil
}

// normalizeDNForCompare normalizes a DN for comparison.
func normalizeDNForCompare(dn string) string {
	return strings.ToLower(strings.TrimSpace(dn))
}

// SetBackend sets the password backend.
func (h *PasswordModifyHandler) SetBackend(backend PasswordBackend) {
	h.config.Backend = backend
}

// SetPolicyManager sets the password policy manager.
func (h *PasswordModifyHandler) SetPolicyManager(manager *password.Manager) {
	h.config.PolicyManager = manager
}

// AddAdminDN adds an admin DN to the list of admin DNs.
func (h *PasswordModifyHandler) AddAdminDN(dn string) {
	h.config.AdminDNs = append(h.config.AdminDNs, dn)
}

// SetRequireTLS sets whether TLS is required for password modifications.
func (h *PasswordModifyHandler) SetRequireTLS(require bool) {
	h.config.RequireTLS = require
}

// Config returns the handler's configuration.
func (h *PasswordModifyHandler) Config() *PasswordModifyConfig {
	return h.config
}
