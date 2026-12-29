package server

import (
	"crypto/tls"

	"github.com/KilimcininKorOglu/oba/internal/ldap"
)

// StartTLSOID names the StartTLS operation (RFC 4511, 4.14).
const StartTLSOID = "1.3.6.1.4.1.1466.20037"

// StartTLSHandler implements the StartTLS extended operation. Register it only
// on a server with a certificate. Without it the client gets protocolError, as
// RFC 4511, 4.14.1 asks for.
type StartTLSHandler struct {
	config *tls.Config
}

// NewStartTLSHandler creates a new StartTLSHandler with the given TLS configuration.
func NewStartTLSHandler(config *tls.Config) *StartTLSHandler {
	return &StartTLSHandler{config: config}
}

// OID returns the object identifier of the StartTLS operation.
func (h *StartTLSHandler) OID() string {
	return StartTLSOID
}

// Handle accepts the request. The handshake starts after the client has the
// response. The user of the connection stays logged in.
func (h *StartTLSHandler) Handle(conn *Connection, req *ExtendedRequest) (*ExtendedResponse, error) {
	if req.Value != nil {
		return RefuseExtended(ldap.ResultProtocolError, "a StartTLS request has no value"), nil
	}
	if conn.IsTLS() {
		return RefuseExtended(ldap.ResultOperationsError, "the connection uses TLS already"), nil
	}
	// RFC 4513, 3.1.1: no TLS while the server still owes responses.
	if req.busy {
		return RefuseExtended(ldap.ResultOperationsError, "another operation is not finished"), nil
	}
	// Somebody else can have sent its updates while nothing protected them.
	if conn.transaction != nil {
		return RefuseExtended(ldap.ResultOperationsError, "a transaction is open"), nil
	}
	return &ExtendedResponse{
		Result:    OperationResult{ResultCode: ldap.ResultSuccess},
		OID:       StartTLSOID,
		afterSend: func() error { return conn.startTLS(h.config) },
	}, nil
}

// startTLS does the handshake. The reader reads no byte more than the request and
// waits for the end of the handshake, so nothing that came before it counts as
// protected.
func (c *Connection) startTLS(config *tls.Config) error {
	tlsConn := tls.Server(c.conn, config)
	if err := c.handshake(tlsConn); err != nil {
		return err
	}
	c.writeMu.Lock()
	c.mu.Lock()
	c.conn = tlsConn
	c.mu.Unlock()
	c.writeMu.Unlock()
	c.SetTLS(true)
	return nil
}
