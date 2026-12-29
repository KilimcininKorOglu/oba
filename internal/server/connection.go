// Package server provides the LDAP server implementation.
package server

import (
	"bytes"
	"context"
	"crypto/tls"
	"crypto/x509"
	"errors"
	"fmt"
	"io"
	"net"
	"slices"
	"sync"
	"time"

	"github.com/KilimcininKorOglu/oba/internal/ber"
	"github.com/KilimcininKorOglu/oba/internal/ldap"
	"github.com/KilimcininKorOglu/oba/internal/logging"
)

// Connection errors
var (
	// ErrConnectionClosed is returned when the connection is closed
	ErrConnectionClosed = errors.New("server: connection closed")
	// ErrInvalidMessage is returned when a message cannot be parsed
	ErrInvalidMessage = errors.New("server: invalid message")
	// ErrMessageTooLarge is returned when a message exceeds the size limit
	ErrMessageTooLarge = errors.New("server: message too large")
	// ErrTLSRequired is returned when TLS is required but not active
	ErrTLSRequired = errors.New("server: TLS required for this operation")
	// errEncodeResponse is returned when a response could not be encoded
	errEncodeResponse = errors.New("server: failed to encode response")
)

// MaxMessageSize is the maximum size of an LDAP message (16 MB)
const MaxMessageSize = 16 * 1024 * 1024

// Connection represents an individual client connection to the LDAP server.
// It manages the connection state, reads LDAP messages from the network,
// dispatches them to appropriate handlers, and sends responses back.
type Connection struct {
	// conn is the underlying network connection
	conn net.Conn
	// server is the parent server instance
	server *Server
	// bindDN is the currently bound DN (empty for anonymous)
	bindDN string
	// authenticated indicates whether the connection is authenticated
	authenticated bool
	// mu protects concurrent access to connection state
	mu sync.Mutex
	// writeMu lets one message out at a time, with its own deadline
	writeMu sync.Mutex
	// closed indicates whether the connection has been closed
	closed bool
	// handler is the operation handler for this connection
	handler *Handler
	// logger is the logger for this connection
	logger logging.Logger
	// requestID is the unique identifier for this connection
	requestID string
	// startTime is when the connection was established
	startTime time.Time
	// isTLS indicates whether the connection is using TLS
	isTLS bool
	// tlsState holds the TLS connection state (nil if not TLS)
	tlsState *tls.ConnectionState
	// clientCert holds the client certificate if provided (nil if not provided)
	clientCert *x509.Certificate
	// persistentSearchHandler handles persistent search requests
	persistentSearchHandler *PersistentSearchHandler
	// requests holds the unfinished operations
	requests *requests
	// persistent waits for the persistent searches, which run beside the worker
	persistent sync.WaitGroup
	// lastWrite is the end of every write when the server stops, else zero
	lastWrite time.Time
}

// Server represents the LDAP server (placeholder for now).
// This will be fully implemented in a separate task.
type Server struct {
	// Handler is the default handler for operations
	Handler *Handler
	// Logger is the server's logger
	Logger logging.Logger
	// Timeouts returns the current limits. Without it there are none.
	Timeouts func() Timeouts
	// Stopping ends when the server stops. Then each connection ends after the
	// change that it runs. Without it the connections do not follow the server.
	Stopping context.Context
}

// NewConnection creates a new Connection for the given network connection.
func NewConnection(conn net.Conn, server *Server) *Connection {
	requestID := logging.GenerateRequestID()

	// Get logger from server or create a nop logger
	var logger logging.Logger
	if server != nil && server.Logger != nil {
		logger = server.Logger.WithSource("ldap").WithRequestID(requestID)
	} else {
		logger = logging.NewNop()
	}

	c := &Connection{
		conn:          conn,
		server:        server,
		bindDN:        "",
		authenticated: false,
		closed:        false,
		logger:        logger,
		requestID:     requestID,
		startTime:     time.Now(),
		isTLS:         false,
		requests:      newRequests(),
	}

	// Create a handler for this connection
	if server != nil && server.Handler != nil {
		c.handler = server.Handler
	} else {
		c.handler = NewHandler()
	}

	return c
}

// Handle serves the connection until it ends. One goroutine reads the messages and
// this one runs the operations, so a client can stop a search that still runs. No
// work for the connection is left when Handle returns.
func (c *Connection) Handle() {
	// This runs at once when the server already stops.
	defer context.AfterFunc(c.stopping(), c.stop)()

	// Log connection established (debug level - not audit relevant)
	c.logger.Debug("connection established",
		"client", c.conn.RemoteAddr().String(),
		"tls", c.isTLS)

	var reader sync.WaitGroup
	reader.Go(c.read)
	c.work()
	c.persistent.Wait()
	if c.stopping().Err() != nil && !c.isClosed() {
		c.Disconnect(ldap.ResultUnavailable, "the server stops")
	}
	c.finish()
	reader.Wait()
}

// noticeOfDisconnectionOID names the message with which the server ends a
// connection on its own (RFC 4511, 4.4.1).
const noticeOfDisconnectionOID = "1.3.6.1.4.1.1466.20036"

// endClosedAccount closes the connection when its user may not work any more, and
// tells if it did. The client gets a notice, because an answer with the rights of
// an anonymous user would look like the result of its own login.
func (c *Connection) endClosedAccount() bool {
	bindDN := c.BindDN()
	if bindDN == "" || c.handler == nil || c.handler.userCheck == nil {
		return false
	}
	reason := c.handler.userCheck(bindDN)
	if reason == nil {
		return false
	}
	c.Logger().Warn("connection ended", "dn", bindDN, "error", reason.DiagnosticMessage)
	c.requests.end(true)
	c.Disconnect(reason.ResultCode, reason.DiagnosticMessage)
	return true
}

// finish closes the connection when all its work is done.
func (c *Connection) finish() {
	// Debug level - not audit relevant
	c.Logger().Debug("connection closed",
		"client", c.RemoteAddr().String(),
		"duration_ms", time.Since(c.startTime).Milliseconds())
	c.closeAndLog()
}

func (c *Connection) closeAndLog() {
	if err := c.Close(); err != nil && !errors.Is(err, net.ErrClosed) {
		c.Logger().Debug("connection close error",
			"error", err.Error(),
			"client", c.RemoteAddr().String())
	}
}

// endReading closes the connection because no more message can be read. A client
// that sent a wrong one learns it (RFC 4511, 4.1.1).
func (c *Connection) endReading(err error) {
	switch {
	case errors.Is(err, io.EOF) || errors.Is(err, net.ErrClosed) || c.isClosed():
	case errors.Is(err, ErrMessageTooLarge) || errors.Is(err, ErrInvalidMessage):
		c.Logger().Warn("protocol error", "error", err.Error(), "client", c.RemoteAddr().String())
		c.Disconnect(ldap.ResultProtocolError, "the server cannot accept the message")
	default:
		c.Logger().Warn("network error", "error", err.Error(), "client", c.RemoteAddr().String())
	}
	c.closeAndLog()
}

// dispatchMessage runs the handler of a request and returns the last response. A
// request without one gets nil.
func (c *Connection) dispatchMessage(msg *request) *ldap.LDAPMessage {
	if c.handler == nil {
		return c.createErrorResponse(msg.MessageID, ldap.ResultUnwillingToPerform, "no handler configured")
	}

	op := msg.operation
	if op.handle == nil {
		return c.createErrorResponse(msg.MessageID, ldap.ResultProtocolError, "unsupported operation")
	}
	if oid := op.unavailableControl(msg.Controls); oid != "" {
		return c.refuseControl(msg, op, oid)
	}
	return op.handle(c, msg)
}

// operation describes a request with a response.
type operation struct {
	handle func(*Connection, *request) *ldap.LDAPMessage
	// response is the tag of the response that ends the operation.
	response int
	// controls are the OIDs of the request controls that fit the operation.
	controls []string
	// interruptible tells that the operation changes nothing and can take long, so
	// it stops when nobody waits for its result.
	interruptible bool
}

var operations = map[ldap.OperationType]operation{
	ldap.ApplicationBindRequest: {handle: (*Connection).handleBind, response: ldap.ApplicationBindResponse},
	ldap.ApplicationSearchRequest: {
		handle: (*Connection).handleSearch, response: ldap.ApplicationSearchResultDone,
		controls: []string{PersistentSearchOID}, interruptible: true,
	},
	ldap.ApplicationAddRequest:      {handle: (*Connection).handleAdd, response: ldap.ApplicationAddResponse},
	ldap.ApplicationDelRequest:      {handle: (*Connection).handleDelete, response: ldap.ApplicationDelResponse},
	ldap.ApplicationModifyRequest:   {handle: (*Connection).handleModify, response: ldap.ApplicationModifyResponse},
	ldap.ApplicationModifyDNRequest: {handle: (*Connection).handleModifyDN, response: ldap.ApplicationModifyDNResponse},
	ldap.ApplicationCompareRequest:  {handle: (*Connection).handleCompare, response: ldap.ApplicationCompareResponse},
	ldap.ApplicationExtendedRequest: {handle: (*Connection).handleExtended, response: ldap.ApplicationExtendedResponse},
}

// unavailableControl returns the OID of the first critical control that does not
// fit the operation, or "". The server ignores such a control when it is not
// critical (RFC 4511, 4.1.11).
func (op operation) unavailableControl(controls []ldap.Control) string {
	for _, control := range controls {
		if control.Criticality && !slices.Contains(op.controls, control.OID) {
			return control.OID
		}
	}
	return ""
}

// refuseControl answers a request that the server does not perform because of a
// critical control.
func (c *Connection) refuseControl(msg *request, op operation, oid string) *ldap.LDAPMessage {
	if op.response == ldap.ApplicationBindResponse {
		c.setUser("", false) // RFC 4513, 4: a bind that fails ends the old login.
	}
	c.Logger().Warn("critical control not available",
		"operation", msg.OperationType().String(), "control", oid, "message_id", msg.MessageID)
	// Each response begins with the fields of LDAPResult and needs no others.
	answer := c.createErrorResponse(msg.MessageID, ldap.ResultUnavailableCriticalExtension, "critical control not available")
	if answer != nil {
		answer.Operation.Tag = op.response
	}
	return answer
}

// setUser sets the user whose rights the next operations have.
func (c *Connection) setUser(bindDN string, authenticated bool) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.bindDN = bindDN
	c.authenticated = authenticated
	c.logger = c.logger.WithUser(bindDN)
}

// handleBind handles a bind request. RFC 4511, 4.2.1: the connection is
// anonymous from the request on until a bind succeeds.
func (c *Connection) handleBind(msg *request) *ldap.LDAPMessage {
	start := time.Now()
	c.setUser("", false)

	req, err := ldap.ParseBindRequest(msg.Operation.Data)
	if err != nil {
		c.logger.Warn("bind request parse error",
			"error", err.Error(),
			"message_id", msg.MessageID)
		if errors.Is(err, ldap.ErrUnknownAuthMethod) { // RFC 4511, 4.2: more choices can exist.
			return c.createBindResponse(msg.MessageID, ldap.ResultAuthMethodNotSupported, "", "unknown authentication method")
		}
		return c.createBindResponse(msg.MessageID, ldap.ResultProtocolError, "", "invalid bind request")
	}

	c.logger.Debug("bind request",
		"dn", req.Name,
		"version", req.Version,
		"auth_method", req.AuthMethod.String(),
		"message_id", msg.MessageID)

	// Call the handler
	result := c.handler.HandleBind(c, req)

	// Update connection state on successful bind
	if result.ResultCode == ldap.ResultSuccess {
		c.setUser(req.Name, !req.IsAnonymous())

		c.logger.Info("bind successful",
			"dn", req.Name,
			"duration_ms", time.Since(start).Milliseconds())
	} else {
		c.logger.Warn("bind failed",
			"dn", req.Name,
			"result_code", result.ResultCode.String(),
			"error", result.DiagnosticMessage,
			"duration_ms", time.Since(start).Milliseconds())
	}

	return c.createBindResponse(msg.MessageID, result.ResultCode, result.MatchedDN, result.DiagnosticMessage)
}

// handleSearch handles a search request.
func (c *Connection) handleSearch(msg *request) *ldap.LDAPMessage {
	start := time.Now()

	req, err := ldap.ParseSearchRequest(msg.Operation.Data)
	if err != nil {
		c.logger.Warn("search request parse error",
			"error", err.Error(),
			"message_id", msg.MessageID)
		return c.createSearchDoneResponse(msg.MessageID, ldap.ResultProtocolError, "", "invalid search request")
	}

	c.logger.Debug("search request",
		"base_dn", req.BaseObject,
		"scope", req.Scope.String(),
		"size_limit", req.SizeLimit,
		"time_limit", req.TimeLimit,
		"message_id", msg.MessageID)

	psCtrl, err := FindPersistentSearchControl(msg.Controls)
	if err != nil {
		c.logger.Warn("persistent search control parse error",
			"error", err.Error(),
			"message_id", msg.MessageID)
		return c.createSearchDoneResponse(msg.MessageID, ldap.ResultProtocolError, "", "invalid persistent search control")
	}
	if psCtrl != nil && c.persistentSearchHandler != nil {
		c.startPersistentSearch(msg, req, psCtrl)
		return nil // The search sends its own responses.
	}
	if psCtrl != nil && psCtrl.Criticality {
		return c.createSearchDoneResponse(msg.MessageID, ldap.ResultUnavailableCriticalExtension, "", "persistent search not supported")
	}

	// Call the handler
	result := c.handler.HandleSearch(msg.ctx, c, req)

	if err := c.sendEntries(msg, result.Entries); err != nil {
		c.logger.Info("search ended early",
			"base_dn", req.BaseObject,
			"reason", err.Error(),
			"duration_ms", time.Since(start).Milliseconds())
		return nil
	}

	// Log search completion
	if result.ResultCode == ldap.ResultSuccess {
		c.logger.Info("search completed",
			"base_dn", req.BaseObject,
			"scope", req.Scope.String(),
			"results", len(result.Entries),
			"duration_ms", time.Since(start).Milliseconds())
	} else {
		c.logger.Warn("search failed",
			"base_dn", req.BaseObject,
			"scope", req.Scope.String(),
			"result_code", result.ResultCode.String(),
			"error", result.DiagnosticMessage,
			"duration_ms", time.Since(start).Milliseconds())
	}

	// Return the search done response
	return c.createSearchDoneResponse(msg.MessageID, result.ResultCode, result.MatchedDN, result.DiagnosticMessage)
}

// startPersistentSearch lets a persistent search run beside the worker.
func (c *Connection) startPersistentSearch(msg *request, req *ldap.SearchRequest, ctrl *PersistentSearchControl) {
	c.logger.Info("starting persistent search",
		"base_dn", req.BaseObject,
		"scope", req.Scope.String(),
		"changes_only", ctrl.ChangesOnly,
		"message_id", msg.MessageID)
	msg.detached = true
	c.persistent.Go(func() {
		defer c.requests.finish(msg)
		c.persistentSearchHandler.Handle(c, msg, req, ctrl)
	})
}

// sendEntries sends the results of a search. It returns an error when the search
// was stopped or the connection has ended.
func (c *Connection) sendEntries(msg *request, entries []*SearchEntry) error {
	for _, entry := range entries {
		if err := c.send(msg, c.createSearchEntryResponse(msg.MessageID, entry)); err != nil {
			return err
		}
	}
	return msg.ctx.Err()
}

// handleAdd handles an add request.
func (c *Connection) handleAdd(msg *request) *ldap.LDAPMessage {
	start := time.Now()

	req, err := ldap.ParseAddRequest(msg.Operation.Data)
	if err != nil {
		c.logger.Warn("add request parse error",
			"error", err.Error(),
			"message_id", msg.MessageID)
		return c.createAddResponse(msg.MessageID, ldap.ResultProtocolError, "", "invalid add request")
	}

	c.logger.Debug("add request",
		"entry", req.Entry,
		"attributes_count", len(req.Attributes),
		"message_id", msg.MessageID)

	// Call the handler
	result := c.handler.HandleAdd(c, req)

	// Log result
	if result.ResultCode == ldap.ResultSuccess {
		c.logger.Info("add successful",
			"entry", req.Entry,
			"duration_ms", time.Since(start).Milliseconds())
	} else {
		c.logger.Warn("add failed",
			"entry", req.Entry,
			"result_code", result.ResultCode.String(),
			"error", result.DiagnosticMessage,
			"duration_ms", time.Since(start).Milliseconds())
	}

	return c.createAddResponse(msg.MessageID, result.ResultCode, result.MatchedDN, result.DiagnosticMessage)
}

// handleDelete handles a delete request.
func (c *Connection) handleDelete(msg *request) *ldap.LDAPMessage {
	start := time.Now()

	req, err := ldap.ParseDeleteRequest(msg.Operation.Data)
	if err != nil {
		c.logger.Warn("delete request parse error",
			"error", err.Error(),
			"message_id", msg.MessageID)
		return c.createDeleteResponse(msg.MessageID, ldap.ResultProtocolError, "", "invalid delete request")
	}

	c.logger.Debug("delete request",
		"dn", req.DN,
		"message_id", msg.MessageID)

	// Call the handler
	result := c.handler.HandleDelete(c, req)

	// Log result
	if result.ResultCode == ldap.ResultSuccess {
		c.logger.Info("delete successful",
			"dn", req.DN,
			"duration_ms", time.Since(start).Milliseconds())
	} else {
		c.logger.Warn("delete failed",
			"dn", req.DN,
			"result_code", result.ResultCode.String(),
			"error", result.DiagnosticMessage,
			"duration_ms", time.Since(start).Milliseconds())
	}

	return c.createDeleteResponse(msg.MessageID, result.ResultCode, result.MatchedDN, result.DiagnosticMessage)
}

// handleModify handles a modify request.
func (c *Connection) handleModify(msg *request) *ldap.LDAPMessage {
	start := time.Now()

	req, err := ldap.ParseModifyRequest(msg.Operation.Data)
	if err != nil {
		c.logger.Warn("modify request parse error",
			"error", err.Error(),
			"message_id", msg.MessageID)
		return c.createModifyResponse(msg.MessageID, ldap.ResultProtocolError, "", "invalid modify request")
	}

	c.logger.Debug("modify request",
		"object", req.Object,
		"changes_count", len(req.Changes),
		"message_id", msg.MessageID)

	// Call the handler
	result := c.handler.HandleModify(c, req)

	// Log result
	if result.ResultCode == ldap.ResultSuccess {
		c.logger.Info("modify successful",
			"object", req.Object,
			"changes_count", len(req.Changes),
			"duration_ms", time.Since(start).Milliseconds())
	} else {
		c.logger.Warn("modify failed",
			"object", req.Object,
			"result_code", result.ResultCode.String(),
			"error", result.DiagnosticMessage,
			"duration_ms", time.Since(start).Milliseconds())
	}

	return c.createModifyResponse(msg.MessageID, result.ResultCode, result.MatchedDN, result.DiagnosticMessage)
}

// handleModifyDN handles a modifydn request.
func (c *Connection) handleModifyDN(msg *request) *ldap.LDAPMessage {
	start := time.Now()

	req, err := ldap.ParseModifyDNRequest(msg.Operation.Data)
	if err != nil {
		c.logger.Warn("modifydn request parse error",
			"error", err.Error(),
			"message_id", msg.MessageID)
		return c.createModifyDNResponse(msg.MessageID, ldap.ResultProtocolError, "", "invalid modifydn request")
	}

	c.logger.Debug("modifydn request",
		"entry", req.Entry,
		"new_rdn", req.NewRDN,
		"delete_old_rdn", req.DeleteOldRDN,
		"new_superior", req.NewSuperior,
		"message_id", msg.MessageID)

	// Call the handler
	result := c.handler.HandleModifyDN(c, req)

	// Log result
	if result.ResultCode == ldap.ResultSuccess {
		c.logger.Info("modifydn successful",
			"entry", req.Entry,
			"new_rdn", req.NewRDN,
			"duration_ms", time.Since(start).Milliseconds())
	} else {
		c.logger.Warn("modifydn failed",
			"entry", req.Entry,
			"result_code", result.ResultCode.String(),
			"error", result.DiagnosticMessage,
			"duration_ms", time.Since(start).Milliseconds())
	}

	return c.createModifyDNResponse(msg.MessageID, result.ResultCode, result.MatchedDN, result.DiagnosticMessage)
}

// handleCompare handles a compare request.
func (c *Connection) handleCompare(msg *request) *ldap.LDAPMessage {
	start := time.Now()

	req, err := ldap.ParseCompareRequest(msg.Operation.Data)
	if err != nil {
		c.logger.Warn("compare request parse error",
			"error", err.Error(),
			"message_id", msg.MessageID)
		return c.createCompareResponse(msg.MessageID, ldap.ResultProtocolError, "", "invalid compare request")
	}

	c.logger.Debug("compare request",
		"dn", req.DN,
		"attribute", req.Attribute,
		"message_id", msg.MessageID)

	// Call the handler
	result := c.handler.HandleCompare(c, req)

	// Log result
	switch result.ResultCode {
	case ldap.ResultCompareTrue:
		c.logger.Info("compare result: true",
			"dn", req.DN,
			"attribute", req.Attribute,
			"duration_ms", time.Since(start).Milliseconds())
	case ldap.ResultCompareFalse:
		c.logger.Info("compare result: false",
			"dn", req.DN,
			"attribute", req.Attribute,
			"duration_ms", time.Since(start).Milliseconds())
	default:
		c.logger.Warn("compare failed",
			"dn", req.DN,
			"attribute", req.Attribute,
			"result_code", result.ResultCode.String(),
			"error", result.DiagnosticMessage,
			"duration_ms", time.Since(start).Milliseconds())
	}

	return c.createCompareResponse(msg.MessageID, result.ResultCode, result.MatchedDN, result.DiagnosticMessage)
}

// handleExtended handles an extended request. The log gets no value of a request,
// because it can hold a password.
func (c *Connection) handleExtended(msg *request) *ldap.LDAPMessage {
	start := time.Now()
	req, err := ParseExtendedRequest(msg.Operation.Data)
	if err != nil {
		c.logger.Warn("extended request parse error", "error", err.Error(), "message_id", msg.MessageID)
		return createExtendedResponse(msg.MessageID, RefuseExtended(ldap.ResultProtocolError, "invalid extended request"))
	}

	req.busy = msg.busy

	resp, err := c.handler.extended.Handle(c, req)
	if resp == nil {
		c.logger.Error("extended operation error", "oid", req.OID, "error", err)
		resp = RefuseExtended(ldap.ResultOther, "internal error")
	}
	if resp.Result.ResultCode == ldap.ResultSuccess {
		c.logger.Info("extended operation successful", "oid", req.OID, "duration_ms", time.Since(start).Milliseconds())
	} else {
		c.logger.Warn("extended operation failed",
			"oid", req.OID,
			"result_code", resp.Result.ResultCode.String(),
			"error", resp.Result.DiagnosticMessage,
			"duration_ms", time.Since(start).Milliseconds())
	}

	msg.afterSend = resp.afterSend
	return createExtendedResponse(msg.MessageID, resp)
}

// ReadMessage reads the next LDAP message from the connection.
func (c *Connection) ReadMessage() (*ldap.LDAPMessage, error) {
	var message bytes.Buffer
	length, err := c.readHeader(&message)
	if err != nil {
		return nil, err
	}
	if length > MaxMessageSize {
		return nil, ErrMessageTooLarge
	}
	// The buffer grows with the data that arrives, so a length without data costs
	// no memory.
	if err := c.readInto(&message, length); err != nil {
		return nil, err
	}
	if err := c.conn.SetReadDeadline(time.Time{}); err != nil {
		return nil, err
	}

	msg, err := ldap.ParseLDAPMessage(message.Bytes())
	if err != nil {
		return nil, fmt.Errorf("%w: %w", ErrInvalidMessage, err)
	}
	return msg, nil
}

// readHeader reads the tag and the length of a message into the buffer and
// returns the length.
func (c *Connection) readHeader(message *bytes.Buffer) (int, error) {
	if err := c.readInto(message, 1); err != nil {
		return 0, err
	}
	// The limit starts with the message, so a client can wait between two.
	if err := c.conn.SetReadDeadline(deadline(c.timeouts().Read)); err != nil {
		return 0, err
	}
	if message.Bytes()[0] != byte(ber.ClassUniversal|ber.TypeConstructed|ber.TagSequence) {
		return 0, ErrInvalidMessage
	}
	if err := c.readInto(message, 1); err != nil {
		return 0, err
	}
	first := message.Bytes()[1]
	if first&ber.LengthLongFormBit == 0 {
		return int(first), nil
	}

	octets := int(first &^ ber.LengthLongFormBit)
	if octets == 0 { // RFC 4511, 5.1 allows only the definite form.
		return 0, ErrInvalidMessage
	}
	if err := c.readInto(message, octets); err != nil {
		return 0, err
	}
	length, err := ber.LongLength(message.Bytes()[2:])
	if err != nil {
		return 0, fmt.Errorf("%w: %w", ErrInvalidMessage, err)
	}
	return length, nil
}

// readInto appends the next n bytes of the connection to the message. An end of
// the connection inside a message is io.ErrUnexpectedEOF.
func (c *Connection) readInto(message *bytes.Buffer, n int) error {
	_, err := io.CopyN(message, c.conn, int64(n))
	if errors.Is(err, io.EOF) && message.Len() > 0 {
		return io.ErrUnexpectedEOF
	}
	return err
}

// WriteMessage writes an LDAP message to the connection. A message that does not
// go out as a whole closes the connection, because the client could not read what
// comes after it.
func (c *Connection) WriteMessage(msg *ldap.LDAPMessage) error {
	return c.write(msg, func() bool { return true })
}

// write writes a message if it may still go out. The check runs under the lock of
// the output, so nothing of a stopped operation comes after its end.
func (c *Connection) write(msg *ldap.LDAPMessage, allowed func() bool) error {
	if msg == nil {
		return errEncodeResponse
	}
	data, err := msg.Encode()
	if err != nil {
		return err
	}

	c.writeMu.Lock()
	defer c.writeMu.Unlock()
	if !allowed() {
		return errStopped
	}
	if c.isClosed() {
		return ErrConnectionClosed
	}
	if err = c.setWriteDeadline(); err == nil {
		_, err = c.conn.Write(data)
	}
	if err != nil {
		return errors.Join(err, c.Close())
	}
	return nil
}

// Close closes the connection and stops its searches.
func (c *Connection) Close() error {
	c.requests.end(false)

	c.mu.Lock()
	defer c.mu.Unlock()
	if c.closed {
		return nil
	}
	c.closed = true
	return c.conn.Close()
}

// isClosed returns whether the connection is closed.
func (c *Connection) isClosed() bool {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.closed
}

// BindDN returns the currently bound DN.
func (c *Connection) BindDN() string {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.bindDN
}

// IsAuthenticated returns whether the connection is authenticated.
func (c *Connection) IsAuthenticated() bool {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.authenticated
}

// RemoteAddr returns the remote address of the connection.
func (c *Connection) RemoteAddr() net.Addr {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.conn.RemoteAddr()
}

// LocalAddr returns the local address of the connection.
func (c *Connection) LocalAddr() net.Addr {
	return c.conn.LocalAddr()
}

// createErrorResponse creates a generic error response.
func (c *Connection) createErrorResponse(messageID int, resultCode ldap.ResultCode, diagnosticMessage string) *ldap.LDAPMessage {
	// Create a generic response - use BindResponse as a fallback
	return c.createBindResponse(messageID, resultCode, "", diagnosticMessage)
}

// createBindResponse creates a BindResponse message.
// BindResponse ::= [APPLICATION 1] SEQUENCE {
//
//	COMPONENTS OF LDAPResult,
//	serverSaslCreds    [7] OCTET STRING OPTIONAL
//
// }
func (c *Connection) createBindResponse(messageID int, resultCode ldap.ResultCode, matchedDN, diagnosticMessage string) *ldap.LDAPMessage {
	encoder := ber.NewBEREncoder(128)

	// Write resultCode (ENUMERATED)
	if err := encoder.WriteEnumerated(int64(resultCode)); err != nil {
		return nil
	}

	// Write matchedDN (LDAPDN - OCTET STRING)
	if err := encoder.WriteOctetString([]byte(matchedDN)); err != nil {
		return nil
	}

	// Write diagnosticMessage (LDAPString - OCTET STRING)
	if err := encoder.WriteOctetString([]byte(diagnosticMessage)); err != nil {
		return nil
	}

	return &ldap.LDAPMessage{
		MessageID: messageID,
		Operation: &ldap.RawOperation{
			Tag:  ldap.ApplicationBindResponse,
			Data: encoder.Bytes(),
		},
	}
}

// createSearchDoneResponse creates a SearchResultDone message.
// SearchResultDone ::= [APPLICATION 5] LDAPResult
func (c *Connection) createSearchDoneResponse(messageID int, resultCode ldap.ResultCode, matchedDN, diagnosticMessage string) *ldap.LDAPMessage {
	encoder := ber.NewBEREncoder(128)

	// Write resultCode (ENUMERATED)
	if err := encoder.WriteEnumerated(int64(resultCode)); err != nil {
		return nil
	}

	// Write matchedDN (LDAPDN - OCTET STRING)
	if err := encoder.WriteOctetString([]byte(matchedDN)); err != nil {
		return nil
	}

	// Write diagnosticMessage (LDAPString - OCTET STRING)
	if err := encoder.WriteOctetString([]byte(diagnosticMessage)); err != nil {
		return nil
	}

	return &ldap.LDAPMessage{
		MessageID: messageID,
		Operation: &ldap.RawOperation{
			Tag:  ldap.ApplicationSearchResultDone,
			Data: encoder.Bytes(),
		},
	}
}

// createSearchEntryResponse creates a SearchResultEntry message.
// SearchResultEntry ::= [APPLICATION 4] SEQUENCE {
//
//	objectName      LDAPDN,
//	attributes      PartialAttributeList
//
// }
func (c *Connection) createSearchEntryResponse(messageID int, entry *SearchEntry) *ldap.LDAPMessage {
	encoder := ber.NewBEREncoder(256)

	// Write objectName (LDAPDN - OCTET STRING)
	if err := encoder.WriteOctetString([]byte(entry.DN)); err != nil {
		return nil
	}

	// Write attributes (SEQUENCE OF PartialAttribute)
	attrListPos := encoder.BeginSequence()

	for _, attr := range entry.Attributes {
		// Write PartialAttribute SEQUENCE
		attrPos := encoder.BeginSequence()

		// Write attribute type
		if err := encoder.WriteOctetString([]byte(attr.Type)); err != nil {
			return nil
		}

		// Write attribute values (SET OF OCTET STRING)
		valSetPos := encoder.BeginSet()
		for _, value := range attr.Values {
			if err := encoder.WriteOctetString(value); err != nil {
				return nil
			}
		}
		if err := encoder.EndSet(valSetPos); err != nil {
			return nil
		}

		if err := encoder.EndSequence(attrPos); err != nil {
			return nil
		}
	}

	if err := encoder.EndSequence(attrListPos); err != nil {
		return nil
	}

	return &ldap.LDAPMessage{
		MessageID: messageID,
		Operation: &ldap.RawOperation{
			Tag:  ldap.ApplicationSearchResultEntry,
			Data: encoder.Bytes(),
		},
	}
}

// createAddResponse creates an AddResponse message.
// AddResponse ::= [APPLICATION 9] LDAPResult
func (c *Connection) createAddResponse(messageID int, resultCode ldap.ResultCode, matchedDN, diagnosticMessage string) *ldap.LDAPMessage {
	encoder := ber.NewBEREncoder(128)

	// Write resultCode (ENUMERATED)
	if err := encoder.WriteEnumerated(int64(resultCode)); err != nil {
		return nil
	}

	// Write matchedDN (LDAPDN - OCTET STRING)
	if err := encoder.WriteOctetString([]byte(matchedDN)); err != nil {
		return nil
	}

	// Write diagnosticMessage (LDAPString - OCTET STRING)
	if err := encoder.WriteOctetString([]byte(diagnosticMessage)); err != nil {
		return nil
	}

	return &ldap.LDAPMessage{
		MessageID: messageID,
		Operation: &ldap.RawOperation{
			Tag:  ldap.ApplicationAddResponse,
			Data: encoder.Bytes(),
		},
	}
}

// createDeleteResponse creates a DelResponse message.
// DelResponse ::= [APPLICATION 11] LDAPResult
func (c *Connection) createDeleteResponse(messageID int, resultCode ldap.ResultCode, matchedDN, diagnosticMessage string) *ldap.LDAPMessage {
	encoder := ber.NewBEREncoder(128)

	// Write resultCode (ENUMERATED)
	if err := encoder.WriteEnumerated(int64(resultCode)); err != nil {
		return nil
	}

	// Write matchedDN (LDAPDN - OCTET STRING)
	if err := encoder.WriteOctetString([]byte(matchedDN)); err != nil {
		return nil
	}

	// Write diagnosticMessage (LDAPString - OCTET STRING)
	if err := encoder.WriteOctetString([]byte(diagnosticMessage)); err != nil {
		return nil
	}

	return &ldap.LDAPMessage{
		MessageID: messageID,
		Operation: &ldap.RawOperation{
			Tag:  ldap.ApplicationDelResponse,
			Data: encoder.Bytes(),
		},
	}
}

// createModifyResponse creates a ModifyResponse message.
// ModifyResponse ::= [APPLICATION 7] LDAPResult
func (c *Connection) createModifyResponse(messageID int, resultCode ldap.ResultCode, matchedDN, diagnosticMessage string) *ldap.LDAPMessage {
	encoder := ber.NewBEREncoder(128)

	// Write resultCode (ENUMERATED)
	if err := encoder.WriteEnumerated(int64(resultCode)); err != nil {
		return nil
	}

	// Write matchedDN (LDAPDN - OCTET STRING)
	if err := encoder.WriteOctetString([]byte(matchedDN)); err != nil {
		return nil
	}

	// Write diagnosticMessage (LDAPString - OCTET STRING)
	if err := encoder.WriteOctetString([]byte(diagnosticMessage)); err != nil {
		return nil
	}

	return &ldap.LDAPMessage{
		MessageID: messageID,
		Operation: &ldap.RawOperation{
			Tag:  ldap.ApplicationModifyResponse,
			Data: encoder.Bytes(),
		},
	}
}

// createModifyDNResponse creates a ModifyDNResponse message.
// ModifyDNResponse ::= [APPLICATION 13] LDAPResult
func (c *Connection) createModifyDNResponse(messageID int, resultCode ldap.ResultCode, matchedDN, diagnosticMessage string) *ldap.LDAPMessage {
	encoder := ber.NewBEREncoder(128)

	// Write resultCode (ENUMERATED)
	if err := encoder.WriteEnumerated(int64(resultCode)); err != nil {
		return nil
	}

	// Write matchedDN (LDAPDN - OCTET STRING)
	if err := encoder.WriteOctetString([]byte(matchedDN)); err != nil {
		return nil
	}

	// Write diagnosticMessage (LDAPString - OCTET STRING)
	if err := encoder.WriteOctetString([]byte(diagnosticMessage)); err != nil {
		return nil
	}

	return &ldap.LDAPMessage{
		MessageID: messageID,
		Operation: &ldap.RawOperation{
			Tag:  ldap.ApplicationModifyDNResponse,
			Data: encoder.Bytes(),
		},
	}
}

// createCompareResponse creates a CompareResponse message.
// CompareResponse ::= [APPLICATION 15] LDAPResult
func (c *Connection) createCompareResponse(messageID int, resultCode ldap.ResultCode, matchedDN, diagnosticMessage string) *ldap.LDAPMessage {
	encoder := ber.NewBEREncoder(128)

	// Write resultCode (ENUMERATED)
	if err := encoder.WriteEnumerated(int64(resultCode)); err != nil {
		return nil
	}

	// Write matchedDN (LDAPDN - OCTET STRING)
	if err := encoder.WriteOctetString([]byte(matchedDN)); err != nil {
		return nil
	}

	// Write diagnosticMessage (LDAPString - OCTET STRING)
	if err := encoder.WriteOctetString([]byte(diagnosticMessage)); err != nil {
		return nil
	}

	return &ldap.LDAPMessage{
		MessageID: messageID,
		Operation: &ldap.RawOperation{
			Tag:  ldap.ApplicationCompareResponse,
			Data: encoder.Bytes(),
		},
	}
}

// Logger returns the logger for this connection.
func (c *Connection) Logger() logging.Logger {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.logger
}

// RequestID returns the unique request ID for this connection.
func (c *Connection) RequestID() string {
	return c.requestID
}

// SetTLS sets whether the connection is using TLS and captures the TLS state.
// If the underlying connection is a TLS connection, it extracts the connection
// state and client certificate (if provided).
func (c *Connection) SetTLS(isTLS bool) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.isTLS = isTLS

	// If TLS is enabled, try to extract TLS state from the connection
	if isTLS {
		if tlsConn, ok := c.conn.(*tls.Conn); ok {
			state := tlsConn.ConnectionState()
			c.tlsState = &state

			// Extract client certificate if provided
			if len(state.PeerCertificates) > 0 {
				c.clientCert = state.PeerCertificates[0]
			}
		}
	} else {
		c.tlsState = nil
		c.clientCert = nil
	}
}

// IsTLS returns whether the connection is using TLS.
func (c *Connection) IsTLS() bool {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.isTLS
}

// RequireTLS checks if the connection is using TLS and returns an error if not.
// This is used to enforce TLS for security-sensitive operations like password changes.
func (c *Connection) RequireTLS() error {
	c.mu.Lock()
	defer c.mu.Unlock()

	if !c.isTLS {
		return ErrTLSRequired
	}
	return nil
}

// GetTLSState returns the TLS connection state if the connection is using TLS.
// Returns nil if the connection is not using TLS.
func (c *Connection) GetTLSState() *tls.ConnectionState {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.tlsState
}

// GetClientCertificate returns the client certificate if one was provided during
// the TLS handshake. Returns nil if no client certificate was provided or if
// the connection is not using TLS.
func (c *Connection) GetClientCertificate() *x509.Certificate {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.clientCert
}

// GetTLSVersion returns the TLS version being used by the connection.
// Returns 0 if the connection is not using TLS.
func (c *Connection) GetTLSVersion() uint16 {
	c.mu.Lock()
	defer c.mu.Unlock()

	if c.tlsState == nil {
		return 0
	}
	return c.tlsState.Version
}

// GetCipherSuite returns the cipher suite being used by the TLS connection.
// Returns 0 if the connection is not using TLS.
func (c *Connection) GetCipherSuite() uint16 {
	c.mu.Lock()
	defer c.mu.Unlock()

	if c.tlsState == nil {
		return 0
	}
	return c.tlsState.CipherSuite
}

// GetServerName returns the server name indicated by the client during TLS handshake.
// Returns an empty string if the connection is not using TLS or if SNI was not used.
func (c *Connection) GetServerName() string {
	c.mu.Lock()
	defer c.mu.Unlock()

	if c.tlsState == nil {
		return ""
	}
	return c.tlsState.ServerName
}

// SetLogger sets the logger for this connection.
func (c *Connection) SetLogger(logger logging.Logger) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.logger = logger
}

// SetPersistentSearchHandler sets the persistent search handler for this connection.
func (c *Connection) SetPersistentSearchHandler(handler *PersistentSearchHandler) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.persistentSearchHandler = handler
}
