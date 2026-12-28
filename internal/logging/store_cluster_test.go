package logging

import (
	"encoding/json"
	"path/filepath"
	"sync/atomic"
	"testing"
	"time"

	"github.com/KilimcininKorOglu/oba/internal/testutil"
)

// follower is a node whose leader takes entries only when it is ready.
type follower struct {
	fakeCluster
	ready    atomic.Bool
	received chan LogEntry
}

func (f *follower) IsLeader() bool     { return false }
func (f *follower) LeaderAddr() string { return "leader" }

func (f *follower) ForwardLog(data []byte) (bool, error) {
	if !f.ready.Load() {
		return false, nil
	}
	var entry LogEntry
	if err := json.Unmarshal(data, &entry); err != nil {
		return false, err
	}
	f.received <- entry
	return true, nil
}

// The logs of every node belong in the replicated log. An entry that the leader
// cannot take now must arrive later, once.
func TestFollowerDeliversLogsToTheLeader(t *testing.T) {
	cluster := &follower{received: make(chan LogEntry, 10)}
	received := cluster.received
	store := openStore(t, LogStoreConfig{MaxEntries: 100})
	store.SetClusterWriter(cluster)
	if err := store.Write("warn", "leader is away", "ldap", "bob", "r-1", nil); err != nil {
		t.Fatalf("write while the leader is away: %v", err)
	}
	stats := testutil.Must(store.GetStats())(t)
	testutil.Equal(t, "entries that wait", stats.RetryCount, 1)

	cluster.ready.Store(true)
	testutil.NoError(t, store.Write("info", "leader is back", "rest", "", "", nil))
	got := make(map[string]LogEntry)
	for range 2 {
		select {
		case entry := <-received:
			got[entry.Message] = entry
		case <-time.After(5 * retryInterval):
			t.Fatalf("the leader received only %v", got)
		}
	}
	late := got["leader is away"]
	testutil.Equal(t, "late entry", late.Level+" "+late.Source+" "+late.User+" "+late.RequestID, "warn ldap bob r-1")

	time.Sleep(retryInterval + 200*time.Millisecond)
	testutil.Equal(t, "entries delivered twice", len(received), 0)
	stats = testutil.Must(store.GetStats())(t)
	testutil.Equal(t, "entries that wait at the end", stats.RetryCount, 0)
}

func TestWriteBuffersWhenClusterModeEnabledAndWriterNotSet(t *testing.T) {
	t.Parallel()

	store, err := NewLogStore(LogStoreConfig{
		Enabled:    true,
		DBPath:     filepath.Join(t.TempDir(), "logdb"),
		MaxEntries: 100,
	})
	if err != nil {
		t.Fatalf("NewLogStore failed: %v", err)
	}
	defer testutil.Close(t, store)

	store.EnableClusterMode()

	if err := store.Write("info", "startup event", "system", "", "", map[string]any{"k": "v"}); err != nil {
		t.Fatalf("Write failed: %v", err)
	}

	if got := store.PendingCount(); got != 1 {
		t.Fatalf("PendingCount = %d, want 1", got)
	}

	entries, total, err := store.Query(QueryOptions{
		Offset: 0,
		Limit:  10,
	})
	if err != nil {
		t.Fatalf("Query failed: %v", err)
	}
	if total != 0 || len(entries) != 0 {
		t.Fatalf("expected no local entries before cluster writer is set, got total=%d len=%d", total, len(entries))
	}

	// Ensure buffered entries are not auto-written locally over a short period.
	time.Sleep(50 * time.Millisecond)
	entries, total, err = store.Query(QueryOptions{Offset: 0, Limit: 10})
	if err != nil {
		t.Fatalf("Query failed: %v", err)
	}
	if total != 0 || len(entries) != 0 {
		t.Fatalf("unexpected local write while cluster writer is nil, total=%d len=%d", total, len(entries))
	}
}
