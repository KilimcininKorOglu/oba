package backend

import (
	"bytes"
	"context"
	"encoding/gob"
	"errors"
	"fmt"

	"github.com/KilimcininKorOglu/oba/internal/acl"
	"github.com/KilimcininKorOglu/oba/internal/replica"
	"github.com/KilimcininKorOglu/oba/internal/schema"
)

// entryChanges is the kind of the requests of this package.
const entryChanges = "entry"

// action tells what a request changes. Servers of different versions exchange
// it, so a name keeps its meaning.
type action string

const (
	addAction      action = "add"
	modifyAction   action = "modify"
	deleteAction   action = "delete"
	moveAction     action = "move"
	unlockAction   action = "unlock"
	loginAction    action = "login"
	schemaAction   action = "schema"
	undefineAction action = "undefine"
	commitAction   action = "commit"
)

// request is a change as the client asked for it. The leader checks the rights
// and the rules, because only its data shows every confirmed change.
type request struct {
	Action action
	User   string // The DN of the user who makes the change
	Own    bool   // The work of a server itself, which needs no rights
	Refer  bool   // See Session.WithReferrals
	Extras Extras

	DN      string
	Entry   *Entry
	Changes []Modification
	Move    *ModifyDNRequest
	Account schema.Key // The account of Login
	Login   recentLogin
	Schema  []byte    // Own definitions to add, or the OID of the one to remove
	Updates []request // The changes of a Transaction, all by User

	// guess tells that the change fails for a wrong password. It stays on this
	// server.
	guess bool
}

// submit has the leader make the change and waits until this server shows it.
func (b *ObaBackend) submit(ctx context.Context, r request) error {
	_, err := b.send(ctx, r)
	return err
}

// send is submit with the reply of Session.finish.
func (b *ObaBackend) send(ctx context.Context, r request) ([]byte, error) {
	var data bytes.Buffer
	if err := gob.NewEncoder(&data).Encode(r); err != nil {
		return nil, fmt.Errorf("backend: encode a change: %w", err)
	}
	return b.store.Submit(ctx, entryChanges, data.Bytes())
}

// service makes the changes on the leader.
func (b *ObaBackend) service() replica.Service {
	// The callers of submit look for the errors with a result code and for these.
	known := []error{ErrAccountDisabled, ErrStorageError, schema.ErrInUse, schema.ErrNoOwnDefinition, schema.ErrDefinition}
	for _, result := range ldapResults {
		known = append(known, result.err)
	}
	return replica.Service{Run: b.run, Errors: known}
}

// readRequest decodes a request and gives each attribute its stored name.
func (b *ObaBackend) readRequest(data []byte) (request, error) {
	var r request
	if err := gob.NewDecoder(bytes.NewReader(data)).Decode(&r); err != nil {
		return request{}, fmt.Errorf("backend: decode a change: %w", err)
	}
	for i := range r.Updates {
		if err := b.prepare(&r.Updates[i]); err != nil {
			return request{}, &replica.StepError{Step: i, Err: err}
		}
	}
	return r, b.prepare(&r)
}

func (b *ObaBackend) prepare(r *request) error {
	if err := b.checkTarget(r); err != nil {
		return err
	}
	return b.resolveNames(r)
}

func (b *ObaBackend) run(ctx context.Context, w replica.Writer, data []byte) error {
	r, err := b.readRequest(data)
	if err != nil {
		return err
	}
	if r.Action == commitAction {
		return b.commit(ctx, w, &r)
	}
	session, err := b.authorize(&r)
	if err != nil {
		return err
	}

	switch r.Action {
	case unlockAction:
		return b.unlock(ctx, w, r.DN, r.User)
	case loginAction:
		return b.addLogins(ctx, w, r.Account, r.Login)
	case schemaAction:
		return b.addDefinitions(ctx, w, r.Schema)
	case undefineAction:
		return b.removeDefinition(ctx, w, string(r.Schema))
	}
	return session.change(ctx, w, &r)
}

// change makes a change that can also be part of a Transaction.
func (s *Session) change(ctx context.Context, w replica.Writer, r *request) error {
	switch r.Action {
	case addAction:
		return s.add(ctx, w, r.Entry, r.User)
	case modifyAction:
		return s.modify(ctx, w, r.DN, r.Changes, r.User)
	case deleteAction:
		return s.delete(ctx, w, r.DN, r.User)
	case moveAction:
		return s.moveTree(ctx, w, r.Move, r.User)
	}
	return fmt.Errorf("backend: unknown change %q", r.Action)
}

// authorize checks the rights of the user and returns the session that makes the
// change.
func (b *ObaBackend) authorize(r *request) (*Session, error) {
	if r.Own {
		return &Session{backend: b, root: true, own: true}, nil
	}
	session := b.As(r.User)
	session.refer, session.extras = r.Refer, r.Extras
	return session, session.checkReferral(r)
}

// permit checks a request against the rights of its user.
func (s *Session) permit(r *request) error {
	switch r.Action {
	case addAction:
		return s.permitAdd(r.Entry)
	case modifyAction:
		return s.permitModify(r.DN, r.Changes)
	case deleteAction:
		return s.requireOn(r.DN, acl.Delete)
	case moveAction:
		if r.Move == nil || r.Move.DN == "" || r.Move.NewRDN == "" {
			return ErrInvalidDN
		}
		return nil // moveTree asks permitMove for each entry of the tree.
	case unlockAction:
		return s.requireOn(r.DN, acl.Write, AccountLockedAttribute)
	case schemaAction, undefineAction:
		return s.requireRoot()
	}
	return ErrInsufficientAccess
}

// requireRoot refuses everybody but the administrator.
func (s *Session) requireRoot() error {
	if s.root {
		return nil
	}
	return ErrInsufficientAccess
}

// write changes the entry with the key. Build reads the entry and returns the
// operation, and no other write of the entry comes in between. A request can come
// a second time, so only build may look at the stored data.
func write(ctx context.Context, w replica.Writer, key schema.Key, build func() (replica.Operation, error)) error {
	return backendError(w.Write(ctx, string(key), build))
}

// backendError returns the backend error for a refusal and every other error
// unchanged.
func backendError(err error) error {
	if refusal, ok := errors.AsType[replica.Refusal](err); ok && refusals[refusal] != nil {
		return refusals[refusal]
	}
	if errors.Is(err, errUnchanged) {
		return nil
	}
	return err
}
