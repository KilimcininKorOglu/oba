package server

import (
	"errors"

	"github.com/KilimcininKorOglu/oba/internal/ber"
	"github.com/KilimcininKorOglu/oba/internal/ldap"
)

// CancelOID names the Cancel operation (RFC 3909). The reader of a connection
// handles it, because it must not wait for the operation that it cancels.
const CancelOID = "1.3.6.1.1.8"

var errCancelRequest = errors.New("server: invalid cancel request")

// parseCancelRequest returns the message ID of the operation to cancel.
//
//	cancelRequestValue ::= SEQUENCE { cancelID MessageID }
func parseCancelRequest(value []byte) (int, error) {
	decoder := ber.NewBERDecoder(value)
	sequence, err := decoder.ReadSequenceContents()
	if err != nil {
		return 0, err
	}
	id, err := sequence.ReadInteger()
	if err != nil {
		return 0, err
	}
	if decoder.Remaining() > 0 || sequence.Remaining() > 0 || id < ldap.MinMessageID || id > ldap.MaxMessageID {
		return 0, errCancelRequest
	}
	return int(id), nil
}

// cancel handles a cancel request. The canceled operation sends its own last
// response.
func (c *Connection) cancel(req *request, value []byte) {
	result := c.cancelResult(req, value)
	c.Logger().Debug("cancel request", "result_code", result.Result.ResultCode.String(), "message_id", req.MessageID)
	err := c.write(createExtendedResponse(req.MessageID, result), func() bool { return true })
	if err != nil && !errors.Is(err, ErrConnectionClosed) {
		c.Logger().Warn("cancel response write error", "error", err.Error(), "message_id", req.MessageID)
	}
}

func (c *Connection) cancelResult(req *request, value []byte) *ExtendedResponse {
	if oid := (operation{}).unavailableControl(req.Controls); oid != "" {
		return RefuseExtended(ldap.ResultUnavailableCriticalExtension, "critical control not available")
	}
	id, err := parseCancelRequest(value)
	if err != nil {
		return RefuseExtended(ldap.ResultProtocolError, "invalid cancel request")
	}
	if id == req.MessageID {
		return RefuseExtended(ldap.ResultCannotCancel, "a cancel request cannot be canceled")
	}
	switch code := c.requests.cancel(id); code {
	case ldap.ResultNoSuchOperation:
		return RefuseExtended(code, "no such operation")
	case ldap.ResultTooLate:
		return RefuseExtended(code, "the operation can no longer be canceled")
	case ldap.ResultCannotCancel:
		return RefuseExtended(code, "the operation cannot be canceled")
	default:
		return &ExtendedResponse{Result: OperationResult{ResultCode: code}}
	}
}

// cancel stops the operation with the message ID and tells the result of the
// cancel request (RFC 3909, 3).
func (r *requests) cancel(messageID int) ldap.ResultCode {
	r.mu.Lock()
	defer r.mu.Unlock()
	req := r.open[messageID]
	switch {
	case req == nil || (req.stopped && !req.canceled):
		return ldap.ResultNoSuchOperation
	case req.operation.response == ldap.ApplicationBindResponse || req.isStartTLS():
		return ldap.ResultCannotCancel
	case req.canceled || (req.running && !req.operation.interruptible):
		return ldap.ResultTooLate
	}
	req.canceled = true
	req.stop()
	return ldap.ResultSuccess
}

func (r *requests) isCanceled(req *request) bool {
	r.mu.Lock()
	defer r.mu.Unlock()
	return req.canceled
}

// canceledResponse returns the last response of a canceled operation. Each response
// begins with the fields of LDAPResult and needs no others.
func (c *Connection) canceledResponse(req *request) *ldap.LDAPMessage {
	response := c.createErrorResponse(req.MessageID, ldap.ResultCanceled, "the client canceled the operation")
	if response != nil {
		response.Operation.Tag = req.operation.response
	}
	return response
}
