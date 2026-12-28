package backend

import (
	"sync"
	"time"
)

// maxRecentNames limits the names in the memory, because a client chooses them.
const maxRecentNames = 10_000

// recentLogins holds the failed logins that are not in the store: those of names
// without an account, and those that wait for the store.
type recentLogins struct {
	mu      sync.Mutex
	states  map[string]loginState
	waiting map[string]bool // The names that storeRecentLogins has to look at
	running bool            // storeRecentLogins runs
}

func newRecentLogins() recentLogins {
	return recentLogins{states: make(map[string]loginState), waiting: make(map[string]bool)}
}

func (r *recentLogins) get(name string) loginState {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.states[name]
}

// fail counts a failed login of a name that has storedFailures in the store. With
// maxAttempts 0 nothing locks it. It tells if storeRecentLogins must start.
func (r *recentLogins) fail(name string, storedFailures, maxAttempts int) bool {
	r.mu.Lock()
	defer r.mu.Unlock()
	state, known := r.states[name]
	if !known {
		r.makeRoom()
	}
	state.Failures++
	if maxAttempts > 0 && storedFailures+state.Failures >= maxAttempts {
		state.LockedAt = time.Now().UTC()
	}
	r.states[name] = state
	r.waiting[name] = true
	start := !r.running
	r.running = true
	return start
}

// makeRoom drops a random name when the memory is full.
func (r *recentLogins) makeRoom() {
	if len(r.states) < maxRecentNames {
		return
	}
	for name := range r.states {
		delete(r.states, name)
		delete(r.waiting, name)
		return
	}
}

// next returns a waiting name with its state. Without one, the caller must end.
func (r *recentLogins) next() (string, loginState, bool) {
	r.mu.Lock()
	defer r.mu.Unlock()
	for name := range r.waiting {
		delete(r.waiting, name)
		return name, r.states[name], true
	}
	r.running = false
	return "", loginState{}, false
}

// retryLater keeps the name waiting. The caller must end.
func (r *recentLogins) retryLater(name string) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if _, known := r.states[name]; known {
		r.waiting[name] = true
	}
	r.running = false
}

// stored takes away what is in the store now. Failures that came after next stay.
func (r *recentLogins) stored(name string, state loginState) {
	r.mu.Lock()
	defer r.mu.Unlock()
	left, known := r.states[name]
	if !known {
		return
	}
	left.Failures -= state.Failures
	if left.Failures <= 0 {
		delete(r.states, name)
		return
	}
	if left.LockedAt.Equal(state.LockedAt) {
		left.LockedAt = time.Time{}
	}
	r.states[name] = left
}

func (r *recentLogins) forget(name string) {
	r.mu.Lock()
	defer r.mu.Unlock()
	delete(r.states, name)
	delete(r.waiting, name)
}

// locked returns the names whose lock holds.
func (r *recentLogins) locked(duration time.Duration) map[string]bool {
	r.mu.Lock()
	defer r.mu.Unlock()
	names := make(map[string]bool)
	for name, state := range r.states {
		if state.locked(duration) {
			names[name] = true
		}
	}
	return names
}
