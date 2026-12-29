// Package server provides the LDAP server implementation.
package server

import (
	"context"
	"errors"
	"net"
	"sync/atomic"

	"github.com/KilimcininKorOglu/oba/internal/ber"
	"github.com/KilimcininKorOglu/oba/internal/ldap"
	"github.com/KilimcininKorOglu/oba/internal/storage"
	"github.com/KilimcininKorOglu/oba/internal/storage/stream"
)

// Persistent Search Control OID (draft-ietf-ldapext-psearch)
const (
	PersistentSearchOID        = "2.16.840.1.113730.3.4.3"
	EntryChangeNotificationOID = "2.16.840.1.113730.3.4.7"
)

// Change types for Persistent Search
const (
	ChangeTypeAdd    = 1
	ChangeTypeDelete = 2
	ChangeTypeModify = 4
	ChangeTypeModDN  = 8
)

// PersistentSearchControl represents the Persistent Search Control.
//
//	PersistentSearch ::= SEQUENCE {
//	    changeTypes INTEGER,
//	    changesOnly BOOLEAN,
//	    returnECs   BOOLEAN
//	}
type PersistentSearchControl struct {
	ChangeTypes int  // Bitmask: 1=add, 2=delete, 4=modify, 8=modDN
	ChangesOnly bool // If true, only return changes (not initial entries)
	ReturnECs   bool // If true, include Entry Change Notification control
	Criticality bool
}

// ParsePersistentSearchControl parses a Persistent Search Control from an LDAP Control.
func ParsePersistentSearchControl(ctrl ldap.Control) (*PersistentSearchControl, error) {
	if ctrl.OID != PersistentSearchOID {
		return nil, nil
	}

	psc := &PersistentSearchControl{
		Criticality: ctrl.Criticality,
		ChangeTypes: ChangeTypeAdd | ChangeTypeDelete | ChangeTypeModify | ChangeTypeModDN, // Default: all
		ChangesOnly: false,
		ReturnECs:   true,
	}

	if len(ctrl.Value) == 0 {
		return psc, nil
	}

	decoder := ber.NewBERDecoder(ctrl.Value)

	// Read SEQUENCE
	_, err := decoder.ExpectSequence()
	if err != nil {
		return nil, err
	}

	// Read changeTypes (INTEGER)
	changeTypes, err := decoder.ReadInteger()
	if err != nil {
		return nil, err
	}
	psc.ChangeTypes = int(changeTypes)

	// Read changesOnly (BOOLEAN)
	changesOnly, err := decoder.ReadBoolean()
	if err != nil {
		return nil, err
	}
	psc.ChangesOnly = changesOnly

	// Read returnECs (BOOLEAN)
	returnECs, err := decoder.ReadBoolean()
	if err != nil {
		return nil, err
	}
	psc.ReturnECs = returnECs

	return psc, nil
}

// FindPersistentSearchControl searches for a Persistent Search Control in controls.
func FindPersistentSearchControl(controls []ldap.Control) (*PersistentSearchControl, error) {
	for _, ctrl := range controls {
		if ctrl.OID == PersistentSearchOID {
			return ParsePersistentSearchControl(ctrl)
		}
	}
	return nil, nil
}

// EntryChangeNotification represents the Entry Change Notification control.
//
//	EntryChangeNotification ::= SEQUENCE {
//	    changeType ENUMERATED { add(1), delete(2), modify(4), modDN(8) },
//	    previousDN LDAPDN OPTIONAL,
//	    changeNumber INTEGER OPTIONAL
//	}
type EntryChangeNotification struct {
	ChangeType   int
	PreviousDN   string // Only for modDN
	ChangeNumber uint64
}

// Encode encodes the EntryChangeNotification to BER format.
func (ecn *EntryChangeNotification) Encode() ([]byte, error) {
	encoder := ber.NewBEREncoder(64)

	seqPos := encoder.BeginSequence()

	// Write changeType (ENUMERATED)
	if err := encoder.WriteEnumerated(int64(ecn.ChangeType)); err != nil {
		return nil, err
	}

	// Write previousDN if present (for modDN)
	if ecn.PreviousDN != "" {
		if err := encoder.WriteOctetString([]byte(ecn.PreviousDN)); err != nil {
			return nil, err
		}
	}

	// Write changeNumber if non-zero
	if ecn.ChangeNumber > 0 {
		// #nosec G115 -- a counter from 0 does not reach 2^63 changes
		if err := encoder.WriteInteger(int64(ecn.ChangeNumber)); err != nil {
			return nil, err
		}
	}

	if err := encoder.EndSequence(seqPos); err != nil {
		return nil, err
	}

	return encoder.Bytes(), nil
}

// ToLDAPControl converts EntryChangeNotification to an ldap.Control.
func (ecn *EntryChangeNotification) ToLDAPControl() (ldap.Control, error) {
	value, err := ecn.Encode()
	if err != nil {
		return ldap.Control{}, err
	}

	return ldap.Control{
		OID:         EntryChangeNotificationOID,
		Criticality: false,
		Value:       value,
	}, nil
}

// PersistentSearchBackend defines the interface for persistent search operations.
// Search, Show and CanFind apply the access rights of the user of the connection.
type PersistentSearchBackend interface {
	// Watch subscribes to these operations on the entries in the scope of the
	// request. It replaces the aliases in the base when the request asks for it. A
	// result means that there is no subscription.
	Watch(conn *Connection, req *ldap.SearchRequest, operations []stream.OperationType) (*stream.Subscriber, *OperationResult)
	// Unwatch removes a subscription.
	Unwatch(id stream.SubscriberID)
	// Search returns the entries that match the request.
	Search(ctx context.Context, conn *Connection, req *ldap.SearchRequest) *SearchResult
	// Show returns the search result for a changed entry, or nil when the user
	// may not find the entry or the request does not match it.
	Show(conn *Connection, req *ldap.SearchRequest, entry *storage.Entry) *SearchEntry
	// CanFind tells if the user may know that an entry with this DN exists.
	CanFind(conn *Connection, req *ldap.SearchRequest, dn string) bool
}

// PersistentSearchHandler handles persistent search requests.
type PersistentSearchHandler struct {
	backend PersistentSearchBackend
	active  atomic.Int32
}

// NewPersistentSearchHandler creates a new persistent search handler.
func NewPersistentSearchHandler(backend PersistentSearchBackend) *PersistentSearchHandler {
	return &PersistentSearchHandler{backend: backend}
}

// Handle runs a persistent search until the operation is stopped or an error
// occurs.
func (h *PersistentSearchHandler) Handle(
	conn *Connection,
	msg *request,
	req *ldap.SearchRequest,
	ctrl *PersistentSearchControl,
) {
	if h.backend == nil {
		h.sendSearchDone(conn, msg, &OperationResult{
			ResultCode: ldap.ResultUnwillingToPerform, DiagnosticMessage: "persistent search not configured",
		})
		return
	}

	// Subscribe to changes
	sub, refused := h.backend.Watch(conn, req, watchedOperations(ctrl.ChangeTypes))
	if refused != nil {
		h.sendSearchDone(conn, msg, refused)
		return
	}
	h.active.Add(1)
	defer func() {
		h.backend.Unwatch(sub.ID)
		h.active.Add(-1)
	}()

	// Send initial results if not changesOnly
	if !ctrl.ChangesOnly {
		if result := h.sendInitialResults(conn, msg, req); result.ResultCode != ldap.ResultSuccess {
			h.sendSearchDone(conn, msg, &result)
			return
		}
	}

	h.sendSearchDone(conn, msg, h.streamChanges(conn, msg, req, sub, ctrl.ReturnECs))
}

// streamChanges sends change events until the subscription or the operation ends,
// and returns the result of the search. Like each request, each event needs the
// right to work in the name of the user.
func (h *PersistentSearchHandler) streamChanges(
	conn *Connection,
	msg *request,
	req *ldap.SearchRequest,
	sub *stream.Subscriber,
	returnECs bool,
) *OperationResult {
	for {
		select {
		case event, ok := <-sub.Channel:
			if !ok || conn.endClosedAccount() {
				return &OperationResult{ResultCode: ldap.ResultSuccess}
			}
			if _, refused := conn.userFor(req.Options.Proxy); refused != nil {
				return refused
			}
			if err := h.sendChangeEvent(conn, msg, req, &event, returnECs); err != nil {
				return &OperationResult{ResultCode: ldap.ResultOperationsError, DiagnosticMessage: err.Error()}
			}

		case <-msg.ctx.Done():
			return &OperationResult{ResultCode: ldap.ResultSuccess}
		}
	}
}

// watchedOperations maps the change types of the control to operations.
func watchedOperations(changeTypes int) []stream.OperationType {
	var ops []stream.OperationType
	for _, m := range []struct {
		changeType int
		op         stream.OperationType
	}{
		{ChangeTypeAdd, stream.OpInsert},
		{ChangeTypeDelete, stream.OpDelete},
		{ChangeTypeModify, stream.OpUpdate},
		{ChangeTypeModDN, stream.OpModifyDN},
	} {
		if changeTypes&m.changeType != 0 {
			ops = append(ops, m.op)
		}
	}
	return ops
}

// sendInitialResults sends the initial search results before streaming changes.
// Any result other than success ends the search.
func (h *PersistentSearchHandler) sendInitialResults(conn *Connection, msg *request, req *ldap.SearchRequest) OperationResult {
	result := h.backend.Search(msg.ctx, conn, req)
	if err := conn.sendFound(msg, result); err != nil {
		return OperationResult{ResultCode: ldap.ResultOperationsError, DiagnosticMessage: err.Error()}
	}
	return result.OperationResult
}

// sendChangeEvent sends a change event as a search result entry, if the user of
// the connection may see it.
func (h *PersistentSearchHandler) sendChangeEvent(
	conn *Connection,
	msg *request,
	req *ldap.SearchRequest,
	event *stream.ChangeEvent,
	returnECs bool,
) error {
	// For delete operations, we can't send the entry or apply the filter (it's gone)
	if event.Operation == stream.OpDelete {
		if !h.backend.CanFind(conn, req, event.DN) {
			return nil
		}
		// Send a minimal entry with just the DN
		searchEntry := &SearchEntry{DN: event.DN}
		var ecn *EntryChangeNotification
		if returnECs {
			ecn = &EntryChangeNotification{
				ChangeType:   ChangeTypeDelete,
				ChangeNumber: event.Token,
			}
		}
		return h.sendSearchEntry(conn, msg, searchEntry, ecn)
	}

	// For other operations, send the entry
	if event.Entry == nil {
		return nil
	}

	searchEntry := h.backend.Show(conn, req, event.Entry)
	if searchEntry == nil {
		return nil
	}

	var ecn *EntryChangeNotification
	if returnECs {
		ecn = h.changeNotification(conn, req, event)
	}
	return h.sendSearchEntry(conn, msg, searchEntry, ecn)
}

// changeNotification describes the change of an entry that still exists. It names
// the previous DN only to a user who may find it.
func (h *PersistentSearchHandler) changeNotification(conn *Connection, req *ldap.SearchRequest, event *stream.ChangeEvent) *EntryChangeNotification {
	ecn := &EntryChangeNotification{ChangeNumber: event.Token}
	switch event.Operation {
	case stream.OpInsert:
		ecn.ChangeType = ChangeTypeAdd
	case stream.OpUpdate:
		ecn.ChangeType = ChangeTypeModify
	case stream.OpModifyDN:
		ecn.ChangeType = ChangeTypeModDN
		if h.backend.CanFind(conn, req, event.OldDN) {
			ecn.PreviousDN = event.OldDN
		}
	}
	return ecn
}

// sendSearchEntry sends a SearchResultEntry message with optional ECN control.
func (h *PersistentSearchHandler) sendSearchEntry(
	conn *Connection,
	msg *request,
	entry *SearchEntry,
	ecn *EntryChangeNotification,
) error {
	response := conn.createSearchEntryResponse(msg.MessageID, entry)
	if response == nil {
		return errEncodeResponse
	}
	if ecn != nil {
		ctrl, err := ecn.ToLDAPControl()
		if err != nil {
			return err
		}
		response.Controls = append(response.Controls, ctrl)
	}
	return conn.send(msg, response)
}

// sendSearchDone sends a SearchResultDone message. The search is over in any
// case, so a failed write is only logged. A client that stopped the search or
// closed the connection expects no message.
func (h *PersistentSearchHandler) sendSearchDone(conn *Connection, msg *request, result *OperationResult) {
	err := conn.reply(msg, msg.result(result))
	if err != nil && !errors.Is(err, errStopped) && !errors.Is(err, ErrConnectionClosed) && !errors.Is(err, net.ErrClosed) {
		conn.Logger().Warn("persistent search done write error",
			"error", err.Error(),
			"message_id", msg.MessageID)
	}
}

// ActiveSessions returns the number of active persistent search sessions.
func (h *PersistentSearchHandler) ActiveSessions() int {
	return int(h.active.Load())
}
