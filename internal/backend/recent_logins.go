package backend

import (
	"maps"
	"sync"
	"time"

	"github.com/KilimcininKorOglu/oba/internal/schema"
)

// maxRecentNames limits the names in the memory, because a client chooses them.
const maxRecentNames = 10_000

// recentLogin is what happened to an account since its stored state.
type recentLogin struct {
	Resets int        // Good logins, which make the stored state void
	State  loginState // The failed logins after the last good one
}

// over returns the present state of an account.
func (r recentLogin) over(stored loginState) loginState {
	if r.Resets > 0 {
		return r.State
	}
	return stored.plus(r.State)
}

// recentLogins holds the logins that are not in the store: those of names without
// an account, and those that wait for the store.
type recentLogins struct {
	mu      sync.Mutex
	logins  map[schema.Key]recentLogin
	waiting map[schema.Key]bool // The names that storeRecentLogins has to look at
	running bool                // storeRecentLogins runs
}

func newRecentLogins() recentLogins {
	return recentLogins{logins: make(map[schema.Key]recentLogin), waiting: make(map[schema.Key]bool)}
}

func (r *recentLogins) get(key schema.Key) recentLogin {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.logins[key]
}

func (r *recentLogins) all() map[schema.Key]recentLogin {
	r.mu.Lock()
	defer r.mu.Unlock()
	return maps.Clone(r.logins)
}

// fail counts a failed login. With maxAttempts 0 nothing locks the name. It tells
// if storeRecentLogins must start.
func (r *recentLogins) fail(key schema.Key, stored loginState, maxAttempts int) bool {
	return r.change(key, func(login *recentLogin) {
		login.State.Failures++
		if maxAttempts > 0 && login.over(stored).Failures >= maxAttempts {
			login.State.LockedAt = time.Now().UTC()
		}
	})
}

// succeed notes a good login. It tells if storeRecentLogins must start.
func (r *recentLogins) succeed(key schema.Key) bool {
	return r.change(key, func(login *recentLogin) {
		*login = recentLogin{Resets: login.Resets + 1}
	})
}

func (r *recentLogins) change(key schema.Key, change func(*recentLogin)) bool {
	r.mu.Lock()
	defer r.mu.Unlock()
	login, known := r.logins[key]
	if !known {
		r.makeRoom()
	}
	change(&login)
	r.logins[key] = login
	r.waiting[key] = true
	start := !r.running
	r.running = true
	return start
}

// makeRoom drops a random name when the memory is full.
func (r *recentLogins) makeRoom() {
	if len(r.logins) < maxRecentNames {
		return
	}
	for key := range r.logins {
		delete(r.logins, key)
		delete(r.waiting, key)
		return
	}
}

// next returns a waiting name. Without one, the caller must end.
func (r *recentLogins) next() (schema.Key, recentLogin, bool) {
	r.mu.Lock()
	defer r.mu.Unlock()
	for key := range r.waiting {
		delete(r.waiting, key)
		return key, r.logins[key], true
	}
	r.running = false
	return "", recentLogin{}, false
}

// retryLater keeps the name waiting. The caller must end.
func (r *recentLogins) retryLater(key schema.Key) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if _, known := r.logins[key]; known {
		r.waiting[key] = true
	}
	r.running = false
}

// stored takes away what is in the store now. What came after next stays.
func (r *recentLogins) stored(key schema.Key, done recentLogin) {
	r.mu.Lock()
	defer r.mu.Unlock()
	left, known := r.logins[key]
	if !known || left.Resets != done.Resets {
		return // A good login came in between, so all that is left is newer.
	}
	left.Resets = 0
	left.State.Failures -= done.State.Failures
	if left.State.Failures <= 0 {
		delete(r.logins, key)
		return
	}
	if left.State.LockedAt.Equal(done.State.LockedAt) {
		left.State.LockedAt = time.Time{}
	}
	r.logins[key] = left
}

func (r *recentLogins) forget(key schema.Key) {
	r.mu.Lock()
	defer r.mu.Unlock()
	delete(r.logins, key)
	delete(r.waiting, key)
}
