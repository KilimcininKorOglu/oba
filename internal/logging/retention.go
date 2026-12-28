package logging

import (
	"errors"
	"fmt"

	"github.com/KilimcininKorOglu/oba/internal/storage"
)

// minTrimBatch is how many entries above the limit a cluster node collects before
// it moves them, so that an archive file does not hold a single line.
const minTrimBatch = 100

// maxTrimBatch limits the entries that a node moves at once. A node of an older
// version never removed any, so the first run after its upgrade can find millions.
const maxTrimBatch = 10000

// trimBatch returns how many entries can be above the limit in a cluster.
func (s *LogStore) trimBatch() uint64 {
	limit := uint64(s.maxEntries) // #nosec G115 -- NewLogStore makes it positive
	return max(limit/10, min(limit, minTrimBatch))
}

// EntryStored tells the store that this cluster node has a new entry. The leader
// skips an ID only when a write fails, so the ID shows how many entries there are.
// The work runs in the background, because the Raft log must not wait for it.
func (s *LogStore) EntryStored(id uint64) {
	s.newest.Store(id)
	if s.trimDue() && s.trimming.CompareAndSwap(false, true) {
		go s.trimWhileDue()
	}
}

// trimDue tells if the store is over its limit by a whole batch.
func (s *LogStore) trimDue() bool {
	limit := uint64(s.maxEntries) // #nosec G115 -- NewLogStore makes it positive
	return s.newest.Load() >= s.dropped.Load()+limit+s.trimBatch()
}

// trimWhileDue removes old entries, also those that become too many meanwhile.
// After an error the next new entry starts it again.
func (s *LogStore) trimWhileDue() {
	limit := uint64(s.maxEntries) // #nosec G115 -- NewLogStore makes it positive
	for {
		err := s.trimReplicated(min(s.newest.Load()-limit, s.dropped.Load()+maxTrimBatch))
		s.trimming.Store(false)
		if err != nil {
			if !errors.Is(err, errStoreClosed) {
				reportError("remove old entries", err)
			}
			return
		}
		if !s.trimDue() || !s.trimming.CompareAndSwap(false, true) {
			return
		}
	}
}

// trimReplicated archives the entries up to the ID upTo and then deletes them on
// this node. Every node does so for itself and has its own copy of the archive.
func (s *LogStore) trimReplicated(upTo uint64) error {
	s.dropMu.Lock()
	defer s.dropMu.Unlock()

	entries, cw, err := s.entriesUpTo(upTo)
	if err != nil {
		return err
	}
	if s.archive != nil && len(entries) > 0 {
		if _, err := s.archive.Archive(entries); err != nil {
			return fmt.Errorf("archive old log entries: %w", err)
		}
	}
	if err := cw.DropLogs(upTo); err != nil {
		return err
	}
	s.dropped.Store(max(upTo, s.dropped.Load()))
	return nil
}

// entriesUpTo returns the stored entries up to the ID upTo.
func (s *LogStore) entriesUpTo(upTo uint64) ([]LogEntry, ClusterWriter, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	if s.db == nil || s.clusterWriter == nil {
		return nil, nil, errStoreClosed
	}
	dropped, err := Dropped(s.db)
	if err != nil {
		return nil, nil, err
	}
	s.dropped.Store(dropped) // The leader can have cleared the log meanwhile.
	var entries []LogEntry
	err = storage.View(s.db, func(tx any) error {
		for id := dropped + 1; id <= upTo; id++ {
			stored, err := find(s.db, tx, EntryDN(id))
			if err != nil {
				return err
			}
			if stored == nil {
				continue
			}
			entry, err := entryToLogEntry(stored)
			if err != nil {
				return err
			}
			entries = append(entries, entry)
		}
		return nil
	})
	return entries, s.clusterWriter, err
}

// takeAll passes all entries to use and then deletes them on all nodes of the
// cluster. Only the leader can do that. New entries of the meantime stay.
func (s *LogStore) takeAll(cw ClusterWriter, use func(entries []LogEntry) error) error {
	s.dropMu.Lock()
	defer s.dropMu.Unlock()
	if !cw.LeaderReady() {
		return errLeaderNotReady
	}

	var entries []LogEntry
	var last uint64
	s.mu.RLock()
	err := errStoreClosed
	if s.db != nil {
		err = s.forEachEntry(func(_ string, entry LogEntry) {
			entries = append(entries, entry)
			last = max(last, entry.ID)
		})
	}
	s.mu.RUnlock()
	if err != nil || len(entries) == 0 {
		return err
	}

	if err := use(entries); err != nil {
		return err
	}
	// This waits for the apply loop, so no lock that a new entry needs is held.
	return cw.DeleteLogs(last)
}
