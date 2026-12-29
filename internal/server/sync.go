package server

import (
	"context"
	"errors"
	"fmt"
	"slices"

	"github.com/KilimcininKorOglu/oba/internal/ber"
	"github.com/KilimcininKorOglu/oba/internal/ldap"
)

// Names of the Content Synchronization Operation (RFC 4533, 2).
const (
	SyncRequestOID = "1.3.6.1.4.1.4203.1.9.1.1"
	SyncStateOID   = "1.3.6.1.4.1.4203.1.9.1.2"
	SyncDoneOID    = "1.3.6.1.4.1.4203.1.9.1.3"
	SyncInfoOID    = "1.3.6.1.4.1.4203.1.9.1.4"
)

// Modes of a Sync Request Control.
const (
	syncRefreshOnly       = 1
	syncRefreshAndPersist = 3
)

// States of an entry in a Sync State Control.
const (
	syncAdd    = 1
	syncModify = 2
)

// Choices of a Sync Info Message.
const (
	syncNewCookie      = 0
	syncRefreshDelete  = 1
	syncRefreshPresent = 2
	syncIDSet          = 3
)

const (
	// maxSyncIDs is how many entries one message can name.
	maxSyncIDs = 10_000
	// syncCookieInterval is how many changes that do not concern the client pass before
	// it gets a new cookie. With an old one, a later request would need more work.
	syncCookieInterval = 1000
)

// SyncControl asks for a copy of the content of a search.
//
//	syncRequestValue ::= SEQUENCE {
//	    mode ENUMERATED { refreshOnly (1), refreshAndPersist (3) },
//	    cookie     syncCookie OPTIONAL,
//	    reloadHint BOOLEAN DEFAULT FALSE }
type SyncControl struct {
	Persist    bool
	Cookie     []byte
	ReloadHint bool
	Critical   bool
}

// FindSyncControl returns the control of a request, or nil when it has none.
func FindSyncControl(controls []ldap.Control) (*SyncControl, error) {
	i := slices.IndexFunc(controls, func(c ldap.Control) bool { return c.OID == SyncRequestOID })
	if i < 0 {
		return nil, nil
	}
	return parseSyncControl(controls[i])
}

func parseSyncControl(control ldap.Control) (*SyncControl, error) {
	decoder := ber.NewBERDecoder(control.Value)
	value, err := decoder.ReadSequenceContents()
	if err != nil {
		return nil, err
	}
	mode, err := value.ReadEnumerated()
	if err != nil {
		return nil, err
	}
	if mode != syncRefreshOnly && mode != syncRefreshAndPersist {
		return nil, fmt.Errorf("%w: mode %d", errControlValue, mode)
	}
	found := &SyncControl{Persist: mode == syncRefreshAndPersist, Critical: control.Criticality}
	if isNext(value, ber.TagOctetString) {
		if found.Cookie, err = value.ReadOctetString(); err != nil {
			return nil, err
		}
	}
	if isNext(value, ber.TagBoolean) {
		if found.ReloadHint, err = value.ReadBoolean(); err != nil {
			return nil, err
		}
	}
	if value.Remaining()+decoder.Remaining() > 0 {
		return nil, errControlValue
	}
	return found, nil
}

// isNext tells if the next value has a universal tag. A wrong tag stays for the check
// of the remaining data.
func isNext(decoder *ber.BERDecoder, tag int) bool {
	if decoder.Remaining() == 0 {
		return false
	}
	class, _, number, err := decoder.PeekTag()
	return err == nil && class == ber.ClassUniversal && number == tag
}

// EntryID is the binary form of an entryUUID.
type EntryID = [16]byte

// SyncEntry is an entry or, with References, a reference of the content.
type SyncEntry struct {
	ID         EntryID
	Entry      *SearchEntry
	References []string
	Known      bool // The client had it before. It has a meaning only after the refresh.
}

// SyncChanges bring the copy of the client to the state of the cookie.
type SyncChanges struct {
	Changed []SyncEntry
	Same    []EntryID // Entries of the content that did not change
	Gone    []EntryID // Entries that are not in the content any more
	Deletes bool      // Gone is complete. Otherwise all unnamed entries are gone.
	Cookie  []byte
}

func (c *SyncChanges) isEmpty() bool { return len(c.Changed)+len(c.Same)+len(c.Gone) == 0 }

// SyncContent is the content of which one client keeps a copy.
type SyncContent interface {
	// Next returns the changes after the last answer, with the rights of the user at
	// this time. A result means that the search is over. It can come with changes.
	Next(ctx context.Context) (*SyncChanges, *OperationResult)
}

// SyncBackend gives the content for a request.
type SyncBackend interface {
	Open(req *ldap.SearchRequest, control *SyncControl) SyncContent
	// Changed returns a channel that closes at the next change of the directory, of
	// the access rules or of the schema.
	Changed() <-chan struct{}
}

// checkSync refuses what does not fit a synchronization. Without a backend for it the
// control is ignored.
func (c *Connection) checkSync(found *searchControls, req *ldap.SearchRequest) *SearchResult {
	if c.syncBackend == nil {
		critical := found.sync.Critical
		found.sync = nil
		if critical {
			return refuseSearch(ldap.ResultUnavailableCriticalExtension, "content synchronization not supported")
		}
		return nil
	}
	switch {
	case req.DerefAliases != ldap.DerefNever && req.DerefAliases != ldap.DerefFindingBaseObj: // RFC 4533, 3.5.2
		return refuseSearch(ldap.ResultProtocolError, "a synchronization follows no aliases below the base")
	case IsRootDSESearch(req):
		return refuseSearch(ldap.ResultUnwillingToPerform, "the root DSE has no entryUUID")
	}
	return found.checkSyncAlone()
}

// checkSyncAlone refuses critical controls that a synchronization cannot follow.
func (found *searchControls) checkSyncAlone() *SearchResult {
	var message string
	switch {
	case found.persistent != nil && found.persistent.Criticality:
		message = "a synchronization is no persistent search"
	case found.page != nil && found.page.Criticality:
		message = "a synchronization has no pages"
	case found.sort != nil && found.sort.Critical:
		message = "a synchronization has no order"
	default:
		return nil
	}
	return refuseSearch(ldap.ResultUnavailableCriticalExtension, message)
}

// startSync answers a synchronization. One that stays open runs beside the worker.
func (c *Connection) startSync(msg *request, req *ldap.SearchRequest, control *SyncControl) {
	c.logger.Info("starting synchronization",
		"base_dn", req.BaseObject,
		"scope", req.Scope.String(),
		"persist", control.Persist,
		"with_cookie", len(control.Cookie) > 0,
		"message_id", msg.MessageID)
	s := &syncSearch{conn: c, msg: msg, req: req, control: control}
	if !control.Persist {
		s.run()
		return
	}
	msg.detached = true
	c.persistent.Go(func() {
		defer c.requests.finish(msg)
		s.run()
	})
}

// syncSearch is one Sync Operation.
type syncSearch struct {
	conn    *Connection
	msg     *request
	req     *ldap.SearchRequest
	control *SyncControl
	quiet   int // Changes since the last cookie that did not concern the client
}

func (s *syncSearch) run() {
	content := s.conn.syncBackend.Open(s.req, s.control)
	changed := s.conn.syncBackend.Changed() // From before the read, so no change is missed
	changes, result, err := s.next(content)
	if err == nil {
		err = s.send(changes, false)
	}
	if err == nil && result == nil && s.control.Persist {
		if err = s.sendInfo(refreshDone(changes)); err == nil {
			changes, result, err = s.follow(content, changed)
		}
	}
	if err != nil {
		s.conn.logger.Info("synchronization ended early", "base_dn", s.req.BaseObject, "reason", err.Error())
	}
	s.finish(changes, result)
}

// next reads the next changes and then checks that the client may still have them. A
// check before the read would miss a right that ends in between, and the client would
// get the result of the read instead of the refusal.
func (s *syncSearch) next(content SyncContent) (*SyncChanges, *OperationResult, error) {
	changes, result := content.Next(s.msg.ctx)
	if s.conn.endClosedAccount() {
		return nil, nil, ErrConnectionClosed
	}
	if _, refused := s.conn.userFor(s.req.Options.Proxy); refused != nil {
		return nil, refused, nil
	}
	return changes, result, nil
}

// follow sends the changes until the search ends.
func (s *syncSearch) follow(content SyncContent, changed <-chan struct{}) (*SyncChanges, *OperationResult, error) {
	for {
		select {
		case <-s.msg.ctx.Done():
			return nil, nil, s.msg.ctx.Err()
		case <-changed:
		}
		changed = s.conn.syncBackend.Changed()
		changes, result, err := s.next(content)
		if err != nil || result != nil {
			return changes, result, err
		}
		if err := s.send(changes, true); err != nil {
			return nil, nil, err
		}
		if err := s.renewCookie(changes); err != nil {
			return nil, nil, err
		}
	}
}

// renewCookie sends the cookie after changes, and from time to time without them.
func (s *syncSearch) renewCookie(changes *SyncChanges) error {
	if s.quiet++; changes.isEmpty() && s.quiet < syncCookieInterval {
		return nil
	}
	s.quiet = 0
	return s.sendInfo(func(encoder *ber.BEREncoder) error {
		return encoder.WriteTaggedValue(syncNewCookie, false, changes.Cookie)
	})
}

// send sends the changed entries and the IDs of the others.
func (s *syncSearch) send(changes *SyncChanges, persisting bool) error {
	if changes == nil {
		return s.msg.ctx.Err()
	}
	for _, entry := range changes.Changed {
		var state int64 = syncAdd
		if persisting && entry.Known {
			state = syncModify
		}
		if err := s.sendEntry(entry, state); err != nil {
			return err
		}
	}
	for ids := range slices.Chunk(changes.Same, maxSyncIDs) {
		if err := s.sendInfo(idSet(ids, false)); err != nil {
			return err
		}
	}
	for ids := range slices.Chunk(changes.Gone, maxSyncIDs) {
		if err := s.sendInfo(idSet(ids, true)); err != nil {
			return err
		}
	}
	return s.msg.ctx.Err()
}

// sendEntry sends an entry with its Sync State Control.
//
//	syncStateValue ::= SEQUENCE {
//	    state ENUMERATED { present (0), add (1), modify (2), delete (3) },
//	    entryUUID syncUUID,
//	    cookie    syncCookie OPTIONAL }
func (s *syncSearch) sendEntry(entry SyncEntry, state int64) error {
	encoder := ber.NewBEREncoder(32)
	pos := encoder.BeginSequence()
	if err := errors.Join(encoder.WriteEnumerated(state), encoder.WriteOctetString(entry.ID[:]), encoder.EndSequence(pos)); err != nil {
		return err
	}
	var response *ldap.LDAPMessage
	if entry.Entry != nil {
		response = s.conn.createSearchEntryResponse(s.msg.MessageID, entry.Entry)
	} else {
		response = createReferenceResponse(s.msg.MessageID, entry.References)
	}
	if response == nil {
		return errEncodeResponse
	}
	response.Controls = []ldap.Control{{OID: SyncStateOID, Value: encoder.Bytes()}}
	return s.conn.send(s.msg, response)
}

// sendInfo sends a Sync Info Message.
//
//	IntermediateResponse ::= [APPLICATION 25] SEQUENCE {
//	    responseName  [0] LDAPOID OPTIONAL,
//	    responseValue [1] OCTET STRING OPTIONAL }
func (s *syncSearch) sendInfo(write func(*ber.BEREncoder) error) error {
	value, encoder := ber.NewBEREncoder(256), ber.NewBEREncoder(256)
	if err := errors.Join(write(value), encoder.WriteTaggedValue(0, false, []byte(SyncInfoOID))); err != nil {
		return err
	}
	if err := encoder.WriteTaggedValue(1, false, value.Bytes()); err != nil {
		return err
	}
	return s.conn.send(s.msg, &ldap.LDAPMessage{
		MessageID: s.msg.MessageID,
		Operation: &ldap.RawOperation{Tag: ldap.ApplicationIntermediateResponse, Data: encoder.Bytes()},
	})
}

// refreshDone returns the value that ends the refresh of a search that stays open.
//
//	refreshDelete  [1] SEQUENCE {
//	    cookie      syncCookie OPTIONAL,
//	    refreshDone BOOLEAN DEFAULT TRUE },
//	refreshPresent [2] SEQUENCE { the same }
func refreshDone(changes *SyncChanges) func(*ber.BEREncoder) error {
	choice := syncRefreshPresent
	if changes.Deletes {
		choice = syncRefreshDelete
	}
	return func(encoder *ber.BEREncoder) error {
		pos := encoder.WriteContextTag(choice, true)
		return errors.Join(encoder.WriteOctetString(changes.Cookie), encoder.EndContextTag(pos))
	}
}

// idSet returns the value that names entries without their content.
//
//	syncIdSet [3] SEQUENCE {
//	    cookie         syncCookie OPTIONAL,
//	    refreshDeletes BOOLEAN DEFAULT FALSE,
//	    syncUUIDs      SET OF syncUUID }
func idSet(ids []EntryID, deleted bool) func(*ber.BEREncoder) error {
	return func(encoder *ber.BEREncoder) error {
		pos := encoder.WriteContextTag(syncIDSet, true)
		if deleted {
			if err := encoder.WriteBoolean(true); err != nil {
				return err
			}
		}
		set := encoder.BeginSet()
		for _, id := range ids {
			if err := encoder.WriteOctetString(id[:]); err != nil {
				return err
			}
		}
		return errors.Join(encoder.EndSet(set), encoder.EndContextTag(pos))
	}
}

// finish sends the last message. A client that stopped the search or closed the
// connection expects none.
//
//	syncDoneValue ::= SEQUENCE {
//	    cookie         syncCookie OPTIONAL,
//	    refreshDeletes BOOLEAN DEFAULT FALSE }
func (s *syncSearch) finish(changes *SyncChanges, result *OperationResult) {
	if result == nil {
		result = &OperationResult{ResultCode: ldap.ResultSuccess}
	}
	if changes == nil {
		changes = &SyncChanges{}
	}
	encoder := ber.NewBEREncoder(128)
	pos := encoder.BeginSequence()
	var err error
	if len(changes.Cookie) > 0 {
		err = encoder.WriteOctetString(changes.Cookie)
	}
	if changes.Deletes {
		err = errors.Join(err, encoder.WriteBoolean(true))
	}
	done := s.msg.result(result)
	if err = errors.Join(err, encoder.EndSequence(pos)); err == nil && done != nil {
		done.Controls = append(done.Controls, ldap.Control{OID: SyncDoneOID, Value: encoder.Bytes()})
	}
	err = errors.Join(err, s.conn.reply(s.msg, done))
	s.conn.logger.Info("synchronization ended",
		"base_dn", s.req.BaseObject,
		"result_code", result.ResultCode.String(),
		"error", errors.Join(err, s.msg.ctx.Err()))
}
