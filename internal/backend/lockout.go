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

// addLogins adds the logins that a server counted to the stored state. Several
// servers can each count less than the limit, so the sum decides about the lock.
func (b *ObaBackend) addLogins(ctx context.Context, w replica.Writer, name string, recent recentLogin) error {
	enabled, maxAttempts, duration := b.GetRateLimitConfig()
	return write(ctx, w, name, func() (replica.Operation, error) {
		before, err := b.storedLogin(name)
		if err != nil {
			return nil, err
		}
		state := recent.over(before)
		full := enabled && maxAttempts > 0 && state.Failures >= maxAttempts
		if full && recent.State.Failures > 0 && !state.locked(duration) {
			state.LockedAt = time.Now().UTC()
		}
		if state == before {
			return nil, errUnchanged
		}
		return b.loginOperation(name, state)
	})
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
	return err != nil || b.recent.get(name).over(stored).locked(duration)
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
	if b.recent.fail(name, stored, maxAttempts) {
		b.loginWriter.Go(b.storeRecentLogins)
	}
}

// RecordAuthSuccess starts the count of an account again. A login must work while
// no leader is there, so it does not wait for the store. Most logins have nothing
// to forget and need no write.
func (b *ObaBackend) RecordAuthSuccess(dn string) {
	if enabled, _, _ := b.GetRateLimitConfig(); !enabled {
		return
	}
	name := normalizeDN(dn)
	stored, err := b.storedLogin(name)
	if err == nil && stored == (loginState{}) && b.recent.get(name) == (recentLogin{}) {
		return
	}
	if b.recent.succeed(name) {
		b.loginWriter.Go(b.storeRecentLogins)
	}
}

// storeRecentLogins moves the logins of accounts from the memory to the store.
// While no leader takes them they stay, and the next login tries again.
func (b *ObaBackend) storeRecentLogins() {
	for {
		name, recent, more := b.recent.next()
		if !more {
			return
		}
		err := b.storeLogin(name, recent)
		switch {
		case err == nil, errors.Is(err, ErrEntryNotFound) && recent.State.Failures == 0:
			b.recent.stored(name, recent)
		case !errors.Is(err, ErrEntryNotFound):
			b.recent.retryLater(name)
			return
		}
	}
}

// storeLogin returns ErrEntryNotFound for a name without an account.
func (b *ObaBackend) storeLogin(name string, recent recentLogin) error {
	if !b.isRoot(name) {
		if _, err := b.getStored(name); errors.Is(err, ErrEntryNotFound) {
			return err
		}
	}
	ctx, cancel := context.WithTimeout(context.Background(), loginTimeout)
	defer cancel()
	return b.submit(ctx, request{Action: loginAction, Own: true, DN: name, Login: recent})
}

// UnlockAccount removes both locks of an account, the one of failed logins and
// the one of an administrator. An account without an entry, such as the root
// account, has only the first one.
func (b *ObaBackend) UnlockAccount(dn, bindDN string) error {
	return b.unlockAccount(request{Action: unlockAction, Own: true, DN: dn, User: bindDN})
}

func (b *ObaBackend) unlockAccount(r request) error {
	if err := b.submit(context.Background(), r); err != nil {
		return err
	}
	b.recent.forget(normalizeDN(r.DN))
	return nil
}

// unlock removes both locks with one command, so an account is never half
// unlocked.
func (b *ObaBackend) unlock(ctx context.Context, w replica.Writer, dn, bindDN string) error {
	name := normalizeDN(dn)
	b.recent.forget(name)
	return write(ctx, w, name, func() (replica.Operation, error) {
		var batch replica.Batch
		login, err := b.storedLogin(name)
		if err != nil {
			return nil, err
		}
		if login != (loginState{}) {
			cleared, err := b.loginOperation(name, loginState{})
			if err != nil {
				return nil, err
			}
			batch = append(batch, cleared)
		}
		entry, err := b.withoutLock(name, bindDN)
		if err != nil {
			return nil, err
		}
		if entry != nil {
			batch = append(batch, replica.Modify{Entry: convertToStorageEntry(entry)})
		}
		if len(batch) == 0 {
			return nil, errUnchanged
		}
		return batch, nil
	})
}

// withoutLock returns the entry without the lock of an administrator, or nil when
// there is no such lock.
func (b *ObaBackend) withoutLock(name, bindDN string) (*Entry, error) {
	entry, err := b.getEntry(name)
	if errors.Is(err, ErrEntryNotFound) {
		return nil, nil
	}
	if err != nil || !entry.HasAttribute(AccountLockedAttribute) {
		return nil, err
	}
	return entry, b.change(entry, []Modification{{Type: ModReplace, Attribute: AccountLockedAttribute}}, bindDN)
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
	states := make(map[string]loginState, len(logins)+1)
	for name, data := range logins {
		var state loginState
		if err := json.Unmarshal(data, &state); err != nil {
			return 0, err
		}
		states[name] = state
	}
	if states[b.rootDN], err = b.storedLogin(b.rootDN); err != nil {
		return 0, err
	}
	for name, recent := range b.recent.all() {
		states[name] = recent.over(states[name])
	}
	count := 0
	for _, state := range states {
		if state.locked(duration) {
			count++
		}
	}
	return count, nil
}
