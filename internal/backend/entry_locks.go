package backend

import (
	"hash/maphash"
	"slices"
	"sync"
)

// entryLocks orders the writes of one entry. A write reads the entry, changes it
// and stores it, in cluster mode through Raft, so no storage transaction covers
// all steps. Without the lock two writes at once would lose the change of one.
type entryLocks struct {
	seed    maphash.Seed
	stripes [64]sync.Mutex
}

func newEntryLocks() *entryLocks {
	return &entryLocks{seed: maphash.MakeSeed()}
}

// lock locks the entries with the normalized DNs and returns the function that
// unlocks them. Entries can share a lock.
func (l *entryLocks) lock(dns ...string) (unlock func()) {
	stripes := make([]uint64, len(dns))
	for i, dn := range dns {
		stripes[i] = maphash.String(l.seed, dn) % uint64(len(l.stripes))
	}
	// One order for all callers prevents a deadlock.
	slices.Sort(stripes)
	stripes = slices.Compact(stripes)

	for _, i := range stripes {
		l.stripes[i].Lock()
	}
	return func() {
		for _, i := range stripes {
			l.stripes[i].Unlock()
		}
	}
}
