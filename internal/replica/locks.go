package replica

import (
	"hash/maphash"
	"sync"
)

// locks orders the writes of one entry. A write reads the entry, changes it and
// waits for the log, so no transaction covers all steps.
type locks struct {
	tree    sync.RWMutex // A change of the whole tree holds it alone.
	seed    maphash.Seed
	stripes [64]sync.Mutex
}

func newLocks() *locks { return &locks{seed: maphash.MakeSeed()} }

// one locks a name and returns the function that unlocks it. Names can share a
// lock.
func (l *locks) one(name string) (unlock func()) {
	stripe := &l.stripes[maphash.String(l.seed, name)%uint64(len(l.stripes))]
	l.tree.RLock()
	stripe.Lock()
	return func() {
		stripe.Unlock()
		l.tree.RUnlock()
	}
}

// all locks every name.
func (l *locks) all() (unlock func()) {
	l.tree.Lock()
	return l.tree.Unlock
}
