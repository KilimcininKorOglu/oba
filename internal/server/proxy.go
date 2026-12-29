package server

import (
	"errors"

	"github.com/KilimcininKorOglu/oba/internal/ldap"
)

// ProxyOID names the control with which a client works in the name of another user
// (RFC 4370).
const ProxyOID = "2.16.840.1.113730.3.4.18"

// ProxyCheck returns the DN of the user whom the identity of a control names, and ""
// for an anonymous one. It returns a result when the user who logged in as login may
// not work in the name of that user.
type ProxyCheck func(login, identity string) (user string, refused *OperationResult)

// SetProxyCheck sets the check. Without one, nobody may work in the name of another
// user.
func (h *Handler) SetProxyCheck(check ProxyCheck) {
	h.proxyCheck = check
}

var (
	errOptionalProxy = errors.New("the control for another user must be critical")
	errSecondProxy   = errors.New("a request works in the name of one user only")
)

// checkProxyControls refuses a control for another user that is not critical, also
// on an operation that ignores other controls. The client would else not notice that
// the operation has its own rights (RFC 4370, 3).
func checkProxyControls(controls []ldap.Control) error {
	count := 0
	for _, control := range controls {
		if control.OID != ProxyOID {
			continue
		}
		if !control.Criticality {
			return errOptionalProxy
		}
		if count++; count > 1 {
			return errSecondProxy
		}
	}
	return nil
}

// chooseUser sets the user whose rights the operation has. It returns a result when the
// login may not work in the name of the user in the control.
func (c *Connection) chooseUser(msg *request) *OperationResult {
	user, refused := c.userFor(msg.options.Proxy)
	msg.options.User = user
	if msg.options.Proxy == nil {
		return nil
	}
	if msg.options.Transaction != nil || msg.isExtended(EndTransactionOID) { // RFC 5805, 4.4
		return &OperationResult{ResultCode: ldap.ResultProtocolError, DiagnosticMessage: "only the start of a transaction names another user"}
	}
	fields := []any{
		"operation", msg.OperationType().String(), "login", c.BindDN(), "identity", *msg.options.Proxy,
		"other_user", user, "message_id", msg.MessageID,
	}
	if refused != nil {
		c.Logger().Warn("work in the name of another user refused", append(fields, "error", refused.DiagnosticMessage)...)
		return refused
	}
	c.Logger().Info("work in the name of another user", fields...)
	return nil
}

// userFor returns the user of an operation: the login, or the one whom the identity
// names.
func (c *Connection) userFor(identity *string) (string, *OperationResult) {
	login := c.BindDN()
	if identity == nil {
		return login, nil
	}
	if login == "" || c.handler.proxyCheck == nil { // RFC 4370, 5
		return "", &OperationResult{ResultCode: ldap.ResultAuthorizationDenied, DiagnosticMessage: "an anonymous user has no other identity"}
	}
	return c.handler.proxyCheck(login, *identity)
}
