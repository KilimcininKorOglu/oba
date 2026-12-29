package server

import (
	"context"
	"errors"
	"fmt"
	"sync"

	"github.com/KilimcininKorOglu/oba/internal/ldap"
)

// maxWaitingRequests is the number of requests that a connection holds while an
// earlier one runs. Together they are not larger than MaxMessageSize.
const maxWaitingRequests = 64

// errStopped is returned for a message of an operation that was stopped.
var errStopped = errors.New("server: the operation was stopped")

// request is an operation of a client from its arrival to its last response. See
// "Operations" in docs/ldap-design.md.
type request struct {
	*ldap.LDAPMessage
	operation operation
	options   ldap.Options // From the controls
	// ctx ends when nobody waits for the result any more.
	ctx    context.Context
	cancel context.CancelFunc
	// detached tells that the operation runs beside the worker.
	detached bool
	// deferred tells that a transaction holds the update.
	deferred bool
	// afterSend runs when the client has the response. An error closes the
	// connection.
	afterSend func() error

	// The lock of requests guards these.
	busy     bool // Another operation was not finished at the arrival.
	running  bool
	stopped  bool
	canceled bool // It was stopped by a cancel request, so it owes a response.
	finished bool
}

func newRequest(msg *ldap.LDAPMessage) *request {
	ctx, cancel := context.WithCancel(context.Background())
	return &request{LDAPMessage: msg, operation: operations[msg.OperationType()], ctx: ctx, cancel: cancel}
}

// requests holds the unfinished operations of a connection. The reader adds them
// and the worker takes them in the same order.
type requests struct {
	mu      sync.Mutex
	changed *sync.Cond
	open    map[int]*request // by message ID, until the last response
	waiting []*request
	bytes   int // size of the waiting requests
	ended   bool
}

func newRequests() *requests {
	r := &requests{open: make(map[int]*request)}
	r.changed = sync.NewCond(&r.mu)
	return r
}

// add puts a request behind the others and waits until there is room. It returns
// false when the connection ends.
func (r *requests) add(req *request) bool {
	r.mu.Lock()
	defer r.mu.Unlock()
	size := len(req.Operation.Data)
	for !r.ended && (len(r.waiting) == maxWaitingRequests || (len(r.waiting) > 0 && r.bytes+size > MaxMessageSize)) {
		r.changed.Wait()
	}
	if r.ended {
		return false
	}
	req.busy = len(r.open) > 0
	r.open[req.MessageID] = req
	r.waiting = append(r.waiting, req)
	r.bytes += size
	r.changed.Broadcast()
	return true
}

// next returns the next request and waits for it. It returns nil when the
// connection has ended and no request is left.
func (r *requests) next() *request {
	r.mu.Lock()
	defer r.mu.Unlock()
	for len(r.waiting) == 0 && !r.ended {
		r.changed.Wait()
	}
	if len(r.waiting) == 0 {
		return nil
	}
	req := r.waiting[0]
	r.waiting[0] = nil
	r.waiting = r.waiting[1:]
	r.bytes -= len(req.Operation.Data)
	req.running = true
	r.changed.Broadcast()
	return req
}

// answer tells if the operation may send a message. The last one frees its
// message ID, so the client can use the ID as soon as it has the response.
func (r *requests) answer(req *request, last bool) bool {
	r.mu.Lock()
	defer r.mu.Unlock()
	if last && r.open[req.MessageID] == req {
		delete(r.open, req.MessageID)
	}
	return !req.stopped
}

// finish marks an operation that does nothing more.
func (r *requests) finish(req *request) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.drop(req)
	r.changed.Broadcast()
}

func (r *requests) waitFinished(req *request) {
	r.mu.Lock()
	defer r.mu.Unlock()
	for !req.finished {
		r.changed.Wait()
	}
}

// isStopped tells if a request was stopped before it ran.
func (r *requests) isStopped(req *request) bool {
	r.mu.Lock()
	defer r.mu.Unlock()
	return req.stopped
}

// abandon stops the operation with the message ID, if it can be stopped now. A
// bind cannot be abandoned (RFC 4511, 4.11), and a change that runs is completed.
func (r *requests) abandon(messageID int) {
	r.mu.Lock()
	defer r.mu.Unlock()
	req := r.open[messageID]
	if req == nil || req.operation.response == ldap.ApplicationBindResponse {
		return
	}
	if !req.running || req.operation.interruptible {
		req.stop()
	}
}

// stopSearches stops the searches that run.
func (r *requests) stopSearches() {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.stopRunning()
}

// end stops the searches and takes no more requests. The other waiting requests
// still run, unless the client lost the right to them.
func (r *requests) end(dropAll bool) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.ended = true
	r.stopRunning()
	var left []*request
	for _, req := range r.waiting {
		if dropAll || req.operation.interruptible {
			req.stop()
			r.drop(req)
			r.bytes -= len(req.Operation.Data)
		} else {
			left = append(left, req)
		}
	}
	r.waiting = left
	r.changed.Broadcast()
}

func (r *requests) stopRunning() {
	for _, req := range r.open {
		if req.running && req.operation.interruptible {
			req.stop()
		}
	}
}

func (r *requests) drop(req *request) {
	if r.open[req.MessageID] == req {
		delete(r.open, req.MessageID)
	}
	req.finished = true
	req.cancel()
}

func (req *request) stop() {
	req.stopped = true
	req.cancel()
}

// read takes the messages of the client until the connection ends. When the client
// ends it, what still runs is stopped or completed without a response (RFC 4511,
// 3.1).
func (c *Connection) read() {
	for {
		msg, err := c.ReadMessage()
		if err == nil {
			err = c.checkRequest(msg)
		}
		if err != nil {
			c.endReading(err)
			return
		}
		if !c.accept(msg) {
			return
		}
	}
}

// checkRequest returns an error for a message that is no request or that has a
// message ID which it must not have (RFC 4511, 4.1.1).
func (c *Connection) checkRequest(msg *ldap.LDAPMessage) error {
	switch msg.OperationType() {
	case ldap.ApplicationUnbindRequest:
		return nil // It ends the session in any case.
	case ldap.ApplicationAbandonRequest:
	default:
		if _, known := operations[msg.OperationType()]; !known {
			return fmt.Errorf("%w: %s is no request", ErrInvalidMessage, msg.OperationType())
		}
	}
	if msg.MessageID == 0 || c.requests.inUse(msg.MessageID) {
		return fmt.Errorf("%w: the message ID %d is not free", ErrInvalidMessage, msg.MessageID)
	}
	return nil
}

// inUse tells if the client still waits for the response with the message ID.
func (r *requests) inUse(messageID int) bool {
	r.mu.Lock()
	defer r.mu.Unlock()
	req := r.open[messageID]
	return req != nil && (!req.stopped || req.canceled)
}

// accept handles a message that arrives. It returns false when the client ends the
// connection. It also returns false when the server ends it, and then the worker
// still sends the last messages.
func (c *Connection) accept(msg *ldap.LDAPMessage) bool {
	req := newRequest(msg)
	switch msg.OperationType() {
	case ldap.ApplicationUnbindRequest:
		c.Logger().Debug("unbind request received", "message_id", msg.MessageID)
		c.closeAndLog()
		return false
	case ldap.ApplicationAbandonRequest:
		c.abandon(req)
		return true
	case ldap.ApplicationBindRequest:
		// RFC 4511, 4.2.1: no operation is left when the bind runs.
		c.requests.stopSearches()
	case ldap.ApplicationExtendedRequest:
		if extended, err := ParseExtendedRequest(msg.Operation.Data); err == nil && extended.OID == CancelOID {
			c.cancel(req, extended.Value)
			return true
		}
	}
	if !c.requests.add(req) {
		return false
	}
	if !req.busy && req.isExtended(StartTLSOID) {
		// What comes next belongs to the handshake or is protected by it.
		c.requests.waitFinished(req)
	}
	return true
}

// isExtended tells if the request is for the extended operation with this name.
func (req *request) isExtended(oid string) bool { return req.extendedOID() == oid }

// extendedOID returns the name of the extended operation, or "" when the request is
// for another one or cannot be read.
func (req *request) extendedOID() string {
	if req.OperationType() != ldap.ApplicationExtendedRequest {
		return ""
	}
	extended, err := ParseExtendedRequest(req.Operation.Data)
	if err != nil {
		return ""
	}
	return extended.OID
}

// abandon handles an abandon request, which has no response (RFC 4511, 4.11).
func (c *Connection) abandon(req *request) {
	if oid := (operation{}).unavailableControl(req.Controls); oid != "" {
		c.Logger().Warn("critical control not available",
			"operation", req.OperationType().String(), "control", oid, "message_id", req.MessageID)
		return
	}
	abandon, err := ldap.ParseAbandonRequest(req.Operation.Data)
	if err != nil {
		c.Logger().Warn("abandon request parse error", "error", err.Error(), "message_id", req.MessageID)
		return
	}
	c.requests.abandon(abandon.MessageID)
}

// work runs the requests one at a time until the connection ends.
func (c *Connection) work() {
	for req := c.requests.next(); req != nil; req = c.requests.next() {
		c.process(req)
		if !req.detached {
			c.requests.finish(req)
		}
	}
}

func (c *Connection) process(req *request) {
	if c.requests.isStopped(req) {
		c.logEnd(c.reply(req, nil))
		return
	}
	if req.OperationType() == ldap.ApplicationBindRequest {
		// A search must not go on with the rights of the new user. This stops
		// also the persistent searches that started after the bind arrived.
		c.requests.stopSearches()
		c.persistent.Wait()
	} else if c.endClosedAccount() {
		return
	}

	response := c.dispatchMessage(req)
	if req.detached {
		return
	}
	c.logEnd(c.complete(req, response))
}

// logEnd logs an error of the last response, unless nobody waits for it.
func (c *Connection) logEnd(err error) {
	if err != nil && !errors.Is(err, errStopped) && !errors.Is(err, ErrConnectionClosed) {
		c.Logger().Warn("connection ended", "error", err.Error(), "client", c.RemoteAddr().String())
	}
}

// complete sends the last response and does what comes after it.
func (c *Connection) complete(req *request, response *ldap.LDAPMessage) error {
	err := c.reply(req, response)
	if err != nil || req.afterSend == nil {
		return err
	}
	if err = req.afterSend(); err != nil {
		return errors.Join(err, c.Close())
	}
	return nil
}

// send writes a message of an operation that has more to come.
func (c *Connection) send(req *request, msg *ldap.LDAPMessage) error {
	return c.write(msg, func() bool { return c.requests.answer(req, false) })
}

// reply writes the last message of an operation, or none for nil. A canceled
// operation ends with the result canceled instead.
func (c *Connection) reply(req *request, msg *ldap.LDAPMessage) error {
	allowed := func() bool { return c.requests.answer(req, true) }
	var err error
	if msg != nil {
		err = c.write(msg, allowed)
	} else if !allowed() {
		err = errStopped
	}
	if errors.Is(err, errStopped) && c.requests.isCanceled(req) {
		return c.write(req.canceledResponse(), func() bool { return true })
	}
	return err
}
