package server

import (
	"crypto/rand"
	"errors"
	"fmt"
	"slices"

	"github.com/KilimcininKorOglu/oba/internal/ber"
	"github.com/KilimcininKorOglu/oba/internal/ldap"
)

const (
	// StartTransactionOID and EndTransactionOID name the operations of RFC 5805.
	StartTransactionOID = "1.3.6.1.1.21.1"
	EndTransactionOID   = "1.3.6.1.1.21.3"

	// TransactionOID names the control that puts an update into a transaction.
	TransactionOID = "1.3.6.1.1.21.2"

	// abortedTransactionOID names the message with which the server ends a
	// transaction on its own.
	abortedTransactionOID = "1.3.6.1.1.21.4"
)

// maxTransactionUpdates is the number of updates in a transaction. Together they are
// not larger than MaxMessageSize.
const maxTransactionUpdates = 1000

// Update is a request that is part of a transaction: an *ldap.AddRequest,
// *ldap.DeleteRequest, *ldap.ModifyRequest, *ldap.ModifyDNRequest or
// *PasswordModifyRequest.
type Update struct {
	MessageID int
	Request   any
}

// TransactionResult is the result of all updates of a transaction.
type TransactionResult struct {
	OperationResult
	// Failed is the message ID of the update that failed, or 0 when the reason is no
	// single update.
	Failed int
	// Updates are the results of the updates in their order. Only a success has them.
	Updates []*OperationResult
}

// TransactionHandler makes all updates with the rights of the user, or none.
type TransactionHandler func(conn *Connection, user string, updates []Update) *TransactionResult

// SetTransactionHandler sets the handler and registers the operations that start
// and end a transaction.
func (h *Handler) SetTransactionHandler(handler TransactionHandler) error {
	return errors.Join(
		h.extended.RegisterFunc(StartTransactionOID, startTransaction),
		h.extended.RegisterFunc(EndTransactionOID, func(conn *Connection, req *ExtendedRequest) (*ExtendedResponse, error) {
			return conn.endTransaction(handler, req.Value)
		}),
	)
}

// transaction holds the updates until the client ends it. Only the worker of the
// connection uses it.
type transaction struct {
	id      string
	proxy   *string // In whose name the client works, or nil
	updates []Update
	bytes   int // Of all requests
}

func startTransaction(conn *Connection, req *ExtendedRequest) (*ExtendedResponse, error) {
	switch {
	case req.Value != nil:
		return RefuseExtended(ldap.ResultProtocolError, "a request to start a transaction has no value"), nil
	case conn.transaction != nil:
		return RefuseExtended(ldap.ResultBusy, "the connection has an open transaction"), nil
	}
	conn.transaction = &transaction{id: rand.Text(), proxy: req.proxy}
	return &ExtendedResponse{Value: []byte(conn.transaction.id)}, nil
}

func (t *transaction) is(id string) bool { return t != nil && t.id == id }

var errNoTransaction = &OperationResult{ResultCode: ldap.ResultUnwillingToPerform, DiagnosticMessage: "no such transaction is open"}

// deferUpdate stores an update for the end of its transaction.
func (c *Connection) deferUpdate(msg *request, update any) *OperationResult {
	t := c.transaction
	size := len(msg.Operation.Data)
	for _, control := range msg.Controls {
		size += len(control.Value)
	}
	switch {
	case !t.is(string(msg.options.Transaction)):
		return errNoTransaction
	case slices.ContainsFunc(t.updates, func(u Update) bool { return u.MessageID == msg.MessageID }):
		return &OperationResult{ResultCode: ldap.ResultProtocolError, DiagnosticMessage: "the transaction has an update with this message ID"}
	case len(t.updates) == maxTransactionUpdates || t.bytes+size > MaxMessageSize:
		return &OperationResult{ResultCode: ldap.ResultAdminLimitExceeded, DiagnosticMessage: "the transaction is too large"}
	}
	t.updates = append(t.updates, Update{MessageID: msg.MessageID, Request: update})
	t.bytes += size
	msg.deferred = true
	c.logger.Debug("update stored for a transaction", "message_id", msg.MessageID)
	return &OperationResult{ResultCode: ldap.ResultSuccess}
}

// checkDeferred ends the open transaction when the server refused one of its
// updates. A client that did not wait for the response would commit the others.
func (c *Connection) checkDeferred(msg *request, response *ldap.LDAPMessage) {
	if msg.deferred || response == nil || !slices.Contains(msg.operation.controls, TransactionOID) {
		return
	}
	if !slices.ContainsFunc(msg.Controls, func(control ldap.Control) bool {
		return control.OID == TransactionOID && c.transaction.is(string(control.Value))
	}) {
		return
	}
	id := c.transaction.id
	c.transaction = nil
	msg.afterSend = func() error {
		// Each response begins with the result code.
		code, err := ber.NewBERDecoder(response.Operation.Data).ReadEnumerated()
		if err != nil {
			return err
		}
		return c.WriteMessage(createExtendedResponse(0, &ExtendedResponse{
			Result: OperationResult{ResultCode: ldap.ResultCode(code), DiagnosticMessage: "an update of the transaction was refused"},
			OID:    abortedTransactionOID,
			Value:  []byte(id),
		}))
	}
}

var errEndTransaction = errors.New("server: invalid request to end a transaction")

// parseEndTransaction reads the value of a request to end a transaction.
//
//	txnEndReq ::= SEQUENCE {
//	    commit         BOOLEAN DEFAULT TRUE,
//	    identifier     OCTET STRING }
func parseEndTransaction(value []byte) (commit bool, id string, err error) {
	decoder := ber.NewBERDecoder(value)
	sequence, err := decoder.ReadSequenceContents()
	if err != nil {
		return false, "", err
	}
	class, _, number, err := sequence.PeekTag()
	if err != nil {
		return false, "", err
	}
	commit = true
	if class == ber.ClassUniversal && number == ber.TagBoolean {
		if commit, err = sequence.ReadBoolean(); err != nil {
			return false, "", err
		}
	}
	identifier, err := sequence.ReadOctetString()
	if err != nil {
		return false, "", err
	}
	if sequence.Remaining() > 0 || decoder.Remaining() > 0 {
		return false, "", errEndTransaction
	}
	return commit, string(identifier), nil
}

func (c *Connection) endTransaction(handler TransactionHandler, value []byte) (*ExtendedResponse, error) {
	commit, id, err := parseEndTransaction(value)
	if err != nil {
		return RefuseExtended(ldap.ResultProtocolError, errEndTransaction.Error()), nil
	}
	t := c.transaction
	if !t.is(id) {
		return &ExtendedResponse{Result: *errNoTransaction}, nil
	}
	c.transaction = nil
	if !commit || len(t.updates) == 0 {
		return &ExtendedResponse{}, nil
	}

	user, refused := c.userFor(t.proxy) // The rules can have changed since the start.
	if refused != nil {
		return &ExtendedResponse{Result: *refused}, nil
	}
	result := handler(c, user, t.updates)
	if result.ResultCode == ldap.ResultSuccess {
		for _, update := range t.updates {
			c.logger.Info("update of a transaction successful",
				"rights_of", user, "request", fmt.Sprintf("%T", update.Request), "entry", update.target(), "message_id", update.MessageID)
		}
	}
	response := &ExtendedResponse{Result: result.OperationResult}
	response.Value, err = result.encodeValue(t.updates)
	return response, err
}

// target returns the entry of the update for the log.
func (u Update) target() string {
	switch request := u.Request.(type) {
	case *ldap.AddRequest:
		return request.Entry
	case *ldap.DeleteRequest:
		return request.DN
	case *ldap.ModifyRequest:
		return request.Object
	case *ldap.ModifyDNRequest:
		return request.Entry
	case *PasswordModifyRequest:
		return string(request.UserIdentity)
	}
	return ""
}

// encodeValue returns the value of the response, or nil when it tells nothing.
//
//	txnEndRes ::= SEQUENCE {
//	    messageID MessageID OPTIONAL,
//	    updatesControls SEQUENCE OF updateControls SEQUENCE {
//	        messageID MessageID,
//	        controls  Controls } OPTIONAL }
func (r *TransactionResult) encodeValue(updates []Update) ([]byte, error) {
	encoder := ber.NewBEREncoder(64)
	value := encoder.BeginSequence()
	if r.Failed != 0 {
		err := errors.Join(encoder.WriteInteger(int64(r.Failed)), encoder.EndSequence(value))
		return encoder.Bytes(), err
	}
	list, found := encoder.BeginSequence(), false
	for i, result := range r.Updates {
		controls, err := result.copyControls()
		if err != nil {
			return nil, err
		}
		if len(controls) == 0 {
			continue
		}
		found = true
		update := encoder.BeginSequence()
		if err := errors.Join(
			encoder.WriteInteger(int64(updates[i].MessageID)),
			ldap.WriteControls(encoder, controls),
			encoder.EndSequence(update),
		); err != nil {
			return nil, err
		}
	}
	if !found {
		return nil, nil
	}
	err := errors.Join(encoder.EndSequence(list), encoder.EndSequence(value))
	return encoder.Bytes(), err
}
