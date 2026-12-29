// Package server provides the LDAP server implementation.
package server

import (
	"github.com/KilimcininKorOglu/oba/internal/ldap"
)

// WhoAmIOID is the OID for the Who Am I extended operation.
// Per RFC 4532: "LDAP Who am I? Operation"
const WhoAmIOID = "1.3.6.1.4.1.4203.1.11.3"

// WhoAmIHandler implements the Who Am I extended operation.
// It returns the user whose rights the operation has, which is useful for debugging
// and connection pools.
//
// Per RFC 4532, the response format is:
// - Empty string for an anonymous user
// - "dn:<DN>" for every other user
type WhoAmIHandler struct{}

// NewWhoAmIHandler creates a new WhoAmIHandler.
func NewWhoAmIHandler() *WhoAmIHandler {
	return &WhoAmIHandler{}
}

// OID returns the object identifier for the Who Am I extended operation.
func (h *WhoAmIHandler) OID() string {
	return WhoAmIOID
}

// Handle returns the authorization identity of the request.
func (h *WhoAmIHandler) Handle(_ *Connection, req *ExtendedRequest) (*ExtendedResponse, error) {
	authzID := ""
	if req.User != "" {
		authzID = "dn:" + req.User
	}

	return &ExtendedResponse{
		Result: OperationResult{
			ResultCode: ldap.ResultSuccess,
		},
		Value: []byte(authzID),
	}, nil
}
