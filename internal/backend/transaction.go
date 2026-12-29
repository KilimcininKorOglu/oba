package backend

import (
	"bytes"
	"context"
	"encoding/gob"
	"errors"
	"fmt"

	"github.com/KilimcininKorOglu/oba/internal/replica"
	"github.com/KilimcininKorOglu/oba/internal/server"
)

// Transaction collects the changes of a client that take effect together or not at
// all. See "Transactions" in docs/ldap-design.md. The zero value is empty.
type Transaction struct {
	updates []update
}

// update is a change that waits for the commit.
type update struct {
	session *Session
	request request
}

// Within returns a session that only collects its changes in the transaction. Each
// change needs its own session, which has the copies after the commit.
func (s *Session) Within(t *Transaction) *Session {
	collecting := *s
	collecting.transaction = t
	return &collecting
}

// Commit makes all changes in their order, or none. When one of them fails, the
// error is a replica.StepError with its number. All sessions have the same user.
func (t *Transaction) Commit(ctx context.Context) error {
	if len(t.updates) == 0 {
		return nil
	}
	user := t.updates[0].session
	r := request{Action: commitAction, User: user.bindDN}
	for i, u := range t.updates {
		if err := u.session.permitGuess(&u.request); err != nil {
			return &replica.StepError{Step: i, Err: err}
		}
		r.Updates = append(r.Updates, u.request)
	}
	reply, err := user.backend.send(ctx, r)
	if failed, ok := errors.AsType[*replica.StepError](err); ok {
		if failed.Step < 0 || failed.Step >= len(t.updates) {
			return failed.Err
		}
		u := t.updates[failed.Step]
		return &replica.StepError{Step: failed.Step, Err: u.session.failure(&u.request, failed.Err)}
	}
	if err != nil {
		return err
	}
	return t.receive(reply)
}

// receive gives each session the copies from trial.result.
func (t *Transaction) receive(reply []byte) error {
	if len(reply) == 0 {
		return nil
	}
	var replies [][]byte
	if err := gob.NewDecoder(bytes.NewReader(reply)).Decode(&replies); err != nil {
		return fmt.Errorf("backend: decode the replies of a transaction: %w", err)
	}
	if len(replies) != len(t.updates) {
		return fmt.Errorf("backend: %d replies for %d changes", len(replies), len(t.updates))
	}
	for i, u := range t.updates {
		if err := u.session.receive(replies[i]); err != nil {
			return err
		}
	}
	return nil
}

// commit makes the changes of a transaction on the leader. Each one is checked
// against the result of those before it.
func (b *ObaBackend) commit(ctx context.Context, w replica.Writer, r *request) error {
	hashes, tests, err := b.hashPasswords(r)
	if err != nil {
		return err
	}
	err = w.WriteTree(ctx, func() (replica.Operation, error) {
		t := &trial{}
		err := b.store.Try(func(txn any, do func(replica.Operation) error) error {
			t.do = do
			inside := &ObaBackend{shared: b.shared, txn: txn, hashes: hashes, tests: tests}
			return t.run(ctx, inside.As(r.User), r.Updates)
		})
		if err != nil {
			return nil, err
		}
		return t.result()
	})
	if _, isStep := errors.AsType[*replica.StepError](err); isStep {
		return err // It holds a backend error already.
	}
	return backendError(err)
}

// hashPasswords returns hashes for the new passwords of a transaction and compares
// them with the used ones. Both take long, and no other change can run during the
// trial. It works only on what the user may write. Everything else fails in the
// trial, or gets its hash and its comparison there.
func (b *ObaBackend) hashPasswords(r *request) (hashes map[string][]string, tests passwordTests, err error) {
	hashes, tests = make(map[string][]string), make(passwordTests)
	user := b.As(r.User)
	for i := range r.Updates {
		if user.permit(&r.Updates[i]) != nil {
			continue
		}
		for _, value := range r.Updates[i].newPasswords() {
			if b.checkPasswordPolicy(value, r.User) != nil {
				continue
			}
			if hash, err := server.ProtectPassword(value); err == nil {
				hashes[value] = append(hashes[value], hash)
			}
		}
		if err := b.testPasswords(&r.Updates[i], r.User, tests); err != nil {
			return nil, nil, err
		}
	}
	return hashes, tests, nil
}

// testPasswords compares the new passwords of a modify with the used ones.
func (b *ObaBackend) testPasswords(r *request, bindDN string, tests passwordTests) error {
	if r.Action != modifyAction {
		return nil
	}
	name, err := b.entryName(r.DN)
	if err != nil {
		return err
	}
	early := &ObaBackend{shared: b.shared, tests: tests}
	return early.policedPasswords(r.Changes, bindDN).prepare(early, name.Key())
}

// newPasswords returns the passwords that a change stores.
func (r *request) newPasswords() []string {
	var values []string
	if r.Entry != nil {
		for name, stored := range r.Entry.Attributes {
			if isPasswordAttribute(name) {
				values = append(values, stored...)
			}
		}
	}
	for _, change := range r.Changes {
		if change.Type != ModDelete && isPasswordAttribute(change.Attribute) {
			values = append(values, change.Values...)
		}
	}
	return values
}

// takeHash returns a hash of hashPasswords, or a new one. Nobody gets the same hash
// twice, because equal hashes show that two users have the same password.
func (b *ObaBackend) takeHash(value string) (string, error) {
	if ready := b.hashes[value]; len(ready) > 0 {
		b.hashes[value] = ready[1:]
		return ready[0], nil
	}
	return server.ProtectPassword(value)
}

// trial is the Writer for the changes of a transaction. It does each operation in
// the trial of the store and collects it for the log.
type trial struct {
	do      func(replica.Operation) error
	batch   replica.Batch
	reply   []byte // Of the last operation
	replies [][]byte
	size    int // Of all replies
}

func (t *trial) run(ctx context.Context, user *Session, updates []request) error {
	for i := range updates {
		if err := ctx.Err(); err != nil {
			return fmt.Errorf("%w: %w", replica.ErrUnavailable, err)
		}
		if err := t.update(ctx, *user, &updates[i]); err != nil {
			return &replica.StepError{Step: i, Err: err}
		}
	}
	return nil
}

func (t *trial) update(ctx context.Context, session Session, r *request) error {
	r.User, r.Own, t.reply = session.bindDN, false, nil
	session.refer, session.extras = r.Refer, r.Extras
	if err := session.checkReferral(r); err != nil {
		return err
	}
	if err := session.change(ctx, t, r); err != nil {
		return err
	}
	if t.size += len(t.reply); t.size > replica.MaxReplySize {
		return replica.ErrReplyTooLarge
	}
	t.replies = append(t.replies, t.reply)
	return nil
}

// Write implements replica.Writer.
func (t *trial) Write(ctx context.Context, _ string, build func() (replica.Operation, error)) error {
	return t.WriteTree(ctx, build)
}

// WriteTree implements replica.Writer.
func (t *trial) WriteTree(_ context.Context, build func() (replica.Operation, error)) error {
	operation, err := build()
	if err != nil {
		return err
	}
	// A Batch holds only single operations, and only the whole command has a reply.
	if answered, ok := operation.(replica.Answered); ok {
		operation, t.reply = answered.Operation, answered.Reply
	}
	if several, ok := operation.(replica.Batch); ok {
		t.batch = append(t.batch, several...)
	} else {
		t.batch = append(t.batch, operation)
	}
	return t.do(operation)
}

// result returns the command for the log.
func (t *trial) result() (replica.Operation, error) {
	if t.size == 0 {
		if len(t.batch) == 0 {
			return nil, errUnchanged
		}
		return t.batch, nil
	}
	var reply bytes.Buffer
	if err := gob.NewEncoder(&reply).Encode(t.replies); err != nil {
		return nil, fmt.Errorf("backend: encode the replies of a transaction: %w", err)
	}
	return replica.Answered{Operation: t.batch, Reply: reply.Bytes()}, nil
}
