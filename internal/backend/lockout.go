package backend

import (
	"context"
	"encoding/json"
	"errors"
	"time"

	"github.com/KilimcininKorOglu/oba/internal/replica"
	"github.com/KilimcininKorOglu/oba/internal/storage/engine"
)

const (
	// rootLoginName is the value with the failed logins of the root account,
	// which has no entry.
	rootLoginName = "root-login"

	// loginTimeout limits how long a change of a counter waits for a leader.
	loginTimeout = time.Second
)

// loginState counts the failed logins of an account since the last good one.
type loginState struct {
	Failures int       `json:"failures"`
	LockedAt time.Time `json:"lockedAt,omitzero"`
}

// locked tells if the lock still holds. A duration of 0 has no end.
func (s loginState) locked(duration time.Duration) bool {
	return !s.LockedAt.IsZero() && (duration == 0 || time.Since(s.LockedAt) < duration)
}

// plus returns the sum of two counts with the later lock.
func (s loginState) plus(other loginState) loginState {
	s.Failures += other.Failures
	if other.LockedAt.After(s.LockedAt) {
		s.LockedAt = other.LockedAt
	}
	return s
}

// storedLogin returns the replicated state of an account.
func (b *ObaBackend) storedLogin(name string) (state loginState, err error) {
	var data []byte
	if b.isRoot(name) {
		data, _, err = b.store.Value(rootLoginName)
	} else {
		data, err = b.store.Login(name)
	}
	if errors.Is(err, replica.InvalidDN) || err == nil && data == nil {
		return state, nil // No account can have such a name.
	}
	if err != nil {
		return state, err
	}
	return state, json.Unmarshal(data, &state)
}

// changeLogin changes the replicated state of an account.
func (b *ObaBackend) changeLogin(name string, change func(loginState) loginState) error {
	ctx, cancel := context.WithTimeout(context.Background(), loginTimeout)
	defer cancel()
	return backendError(b.store.Write(ctx, name, func() (replica.Operation, error) {
		before, err := b.storedLogin(name)
		if err != nil {
			return nil, err
		}
		state := change(before)
		if state == before {
			return nil, errUnchanged
		}
		return b.loginOperation(name, state)
	}))
}

func (b *ObaBackend) loginOperation(name string, state loginState) (replica.Operation, error) {
	var data []byte
	if state != (loginState{}) {
		var err error
		if data, err = json.Marshal(state); err != nil {
			return nil, err
		}
	}
	if b.isRoot(name) {
		return replica.Set{Name: rootLoginName, Value: data}, nil
	}
	return replica.SetLogin{DN: name, State: data}, nil
}

// clearLogin forgets the failed logins and the lock of an account.
func (b *ObaBackend) clearLogin(dn string) error {
	name := normalizeDN(dn)
	b.recent.forget(name)
	// Most logins have nothing to clear and need no write.
	if state, err := b.storedLogin(name); err != nil || state == (loginState{}) {
		return err
	}
	err := b.changeLogin(name, func(loginState) loginState { return loginState{} })
	if errors.Is(err, ErrEntryNotFound) {
		return nil // The counter is gone with its entry.
	}
	return err
}

// IsAccountLocked checks if failed logins have locked an account. Bind checks the
// lock of an administrator, because only a client with the password may learn it.
func (b *ObaBackend) IsAccountLocked(dn string) bool {
	enabled, _, duration := b.GetRateLimitConfig()
	if !enabled {
		return false
	}
	name := normalizeDN(dn)
	stored, err := b.storedLogin(name)
	// A counter that cannot be read must not open the account.
	return err != nil || stored.locked(duration) || b.recent.get(name).locked(duration)
}

// LockStatus tells if an account is locked, by failed logins or by an
// administrator.
func (b *ObaBackend) LockStatus(dn string) (bool, error) {
	if b.IsAccountLocked(dn) {
		return true, nil
	}
	entry, err := b.getEntry(normalizeDN(dn))
	if errors.Is(err, ErrEntryNotFound) {
		return false, nil
	}
	return err == nil && entry.HasAttribute(AccountLockedAttribute), err
}

// RecordAuthFailure counts a failed login. It counts in the memory of this server
// first and stores the count of an existing account in the background. The answer
// to the client then takes as long for a name without an account, and such names
// do not fill the replicated log.
func (b *ObaBackend) RecordAuthFailure(dn string) {
	enabled, maxAttempts, _ := b.GetRateLimitConfig()
	name, err := writtenDN(dn)
	if !enabled || err != nil || len(name) > engine.MaxDNSize {
		return // No account can have an invalid name, and it could be very long.
	}
	stored, err := b.storedLogin(name)
	if err != nil {
		stored = loginState{} // The count in memory still locks the account.
	}
	if b.recent.fail(name, stored.Failures, maxAttempts) {
		b.loginWriter.Go(b.storeRecentLogins)
	}
}

// storeRecentLogins moves the failed logins of accounts from the memory to the
// store. While no leader takes them they stay, and the next failure tries again.
func (b *ObaBackend) storeRecentLogins() {
	for {
		name, state, more := b.recent.next()
		if !more {
			return
		}
		err := ErrEntryNotFound
		if b.hasAccount(name) {
			err = b.changeLogin(name, state.plus)
		}
		switch {
		case err == nil:
			b.recent.stored(name, state)
		case !errors.Is(err, ErrEntryNotFound):
			b.recent.retryLater(name)
			return
		}
	}
}

func (b *ObaBackend) hasAccount(name string) bool {
	if b.isRoot(name) {
		return true
	}
	_, err := b.getStored(name)
	return !errors.Is(err, ErrEntryNotFound)
}

// RecordAuthSuccess records a successful authentication.
func (b *ObaBackend) RecordAuthSuccess(dn string) {
	if enabled, _, _ := b.GetRateLimitConfig(); !enabled {
		return
	}
	if err := b.clearLogin(dn); err != nil {
		// The old failures still count, so the account locks earlier and never
		// later. The login itself is good.
		return
	}
}

// UnlockAccount removes both locks of an account, the one of failed logins and
// the one of an administrator. An account without an entry, such as the root
// account, has only the first one.
func (b *ObaBackend) UnlockAccount(dn, bindDN string) error {
	if err := b.clearLogin(dn); err != nil {
		return err
	}
	entry, err := b.getEntry(normalizeDN(dn))
	if errors.Is(err, ErrEntryNotFound) {
		return nil
	}
	if err != nil || !entry.HasAttribute(AccountLockedAttribute) {
		return err
	}
	return b.ModifyWithBindDN(dn, []Modification{{Type: ModReplace, Attribute: AccountLockedAttribute}}, bindDN)
}

// GetLockedAccountCount returns the number of names that failed logins have
// locked.
func (b *ObaBackend) GetLockedAccountCount() (int, error) {
	enabled, _, duration := b.GetRateLimitConfig()
	if !enabled {
		return 0, nil
	}
	logins, err := b.store.Logins()
	if err != nil {
		return 0, err
	}
	root, err := b.storedLogin(b.rootDN)
	if err != nil {
		return 0, err
	}
	locked := b.recent.locked(duration)
	if root.locked(duration) {
		locked[b.rootDN] = true
	}
	for name, data := range logins {
		var state loginState
		if err := json.Unmarshal(data, &state); err != nil {
			return 0, err
		}
		if state.locked(duration) {
			locked[name] = true
		}
	}
	return len(locked), nil
}
