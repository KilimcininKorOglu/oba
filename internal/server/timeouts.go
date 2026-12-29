package server

import (
	"context"
	"crypto/tls"
	"errors"
	"net"
	"time"

	"github.com/KilimcininKorOglu/oba/internal/ldap"
)

// Timeouts limit how long a client can hold a connection inside a message. Zero
// means no limit. A connection between two messages has no limit, because
// connection pools and persistent searches need it.
type Timeouts struct {
	// Read is the longest time from the first byte of a message to its last, and
	// for a TLS handshake.
	Read time.Duration
	// Write is the longest time in which the client must take one message.
	Write time.Duration
}

// timeouts returns the limits that hold now.
func (c *Connection) timeouts() Timeouts {
	if c.server == nil || c.server.Timeouts == nil {
		return Timeouts{}
	}
	return c.server.Timeouts()
}

// deadline returns the end of a limit that starts now, or the zero time, which
// removes a deadline from a connection.
func deadline(limit time.Duration) time.Time {
	if limit <= 0 {
		return time.Time{}
	}
	return time.Now().Add(limit)
}

// AcceptTLS does the TLS handshake of an LDAPS connection.
func (c *Connection) AcceptTLS() error {
	tlsConn, ok := c.conn.(*tls.Conn)
	if !ok {
		return ErrTLSRequired
	}
	if err := c.handshake(tlsConn); err != nil {
		return err
	}
	c.SetTLS(true)
	return nil
}

func (c *Connection) handshake(conn *tls.Conn) error {
	ctx := context.Background()
	if limit := c.timeouts().Read; limit > 0 {
		var cancel context.CancelFunc
		ctx, cancel = context.WithTimeout(ctx, limit)
		defer cancel()
	}
	return conn.HandshakeContext(ctx)
}

// Disconnect ends the connection and tells the client why, with a Notice of
// Disconnection (RFC 4511, 4.4.1).
func (c *Connection) Disconnect(code ldap.ResultCode, message string) {
	result := OperationResult{ResultCode: code, DiagnosticMessage: message}
	err := c.WriteMessage(createExtendedResponse(0, &ExtendedResponse{Result: result, OID: noticeOfDisconnectionOID}))
	if err = errors.Join(err, c.Close()); err != nil && !errors.Is(err, net.ErrClosed) {
		c.Logger().Debug("notice of disconnection failed", "error", err.Error())
	}
}
