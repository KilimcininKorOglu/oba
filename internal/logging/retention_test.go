package logging

import (
	"testing"
	"time"

	"github.com/KilimcininKorOglu/oba/internal/storage"
	"github.com/KilimcininKorOglu/oba/internal/testutil"
)

// oneNode is a cluster of one node that applies each command at once.
type oneNode struct {
	fakeCluster
	store *LogStore
	log   []*storage.Entry // the commands, for a replay
}

func (n *oneNode) PutLog(entry *storage.Entry) error {
	n.log = append(n.log, entry.Clone())
	return n.apply(entry)
}

func (n *oneNode) apply(entry *storage.Entry) error {
	stored := false
	err := storage.Update(n.store.db, func(tx any) error {
		var err error
		stored, err = StoreReplicated(n.store.db, tx, entry)
		return err
	})
	if stored {
		n.store.EntryStored(EntryID(entry.DN))
	}
	return err
}

func (n *oneNode) DeleteLogs(upTo uint64) error { return Clear(n.store.db, upTo) }
func (n *oneNode) DropLogs(upTo uint64) error   { return Drop(n.store.db, upTo) }

// waitTrimmed waits until no more entries than allowed are in the store.
func waitTrimmed(t *testing.T, store *LogStore, most int) int {
	t.Helper()
	count := countLogs(t, store, QueryOptions{})
	for deadline := time.Now().Add(10 * time.Second); count > most; count = countLogs(t, store, QueryOptions{}) {
		if time.Now().After(deadline) {
			t.Fatalf("the store holds %d entries, want at most %d", count, most)
		}
		time.Sleep(10 * time.Millisecond)
	}
	return count
}

// maxEntries limits the log in a cluster as on a single server: older entries
// move to the archive, each once, also when a restarted node applies the
// commands of the Raft log again.
func TestClusterKeepsLogWithinLimit(t *testing.T) {
	const limit, written = 10, 57
	store := openStore(t, LogStoreConfig{MaxEntries: limit, ArchiveDir: t.TempDir()})
	node := &oneNode{store: store}
	store.SetClusterWriter(node)

	writeLogs(t, store, written)
	if count := waitTrimmed(t, store, 2*limit-1); count < limit {
		t.Errorf("the store holds %d entries, want the last %d", count, limit)
	}
	testutil.Equal(t, "store and archive", countLogs(t, store, QueryOptions{IncludeArchive: true}), written)
	last := node.log[len(node.log)-1]
	testutil.Equal(t, "ID of the last entry", EntryID(last.DN), written) // The limit counts IDs.
	testutil.Equal(t, "newest entry in the store", countLogs(t, store, QueryOptions{Search: "message 56"}), 1)
	testutil.Equal(t, "oldest entry in the store", countLogs(t, store, QueryOptions{Search: "message 0"}), 0)

	for _, entry := range node.log {
		testutil.NoError(t, node.apply(entry))
	}
	waitTrimmed(t, store, 2*limit-1)
	testutil.Equal(t, "store and archive after a replay", countLogs(t, store, QueryOptions{IncludeArchive: true}), written)
}

// After an administrator clears the log of a cluster it is empty, stays empty
// after a replay and takes new entries.
func TestClusterClearRemovesEntries(t *testing.T) {
	store := openStore(t, LogStoreConfig{})
	node := &oneNode{store: store}
	store.SetClusterWriter(node)
	writeLogs(t, store, 5)
	testutil.NoError(t, store.Clear())
	testutil.Equal(t, "entries after the clear", countLogs(t, store, QueryOptions{}), 0)

	for _, entry := range node.log {
		testutil.NoError(t, node.apply(entry))
	}
	testutil.Equal(t, "entries after a replay", countLogs(t, store, QueryOptions{}), 0)
	writeLogs(t, store, 3)
	testutil.Equal(t, "new entries", countLogs(t, store, QueryOptions{}), 3)
}
