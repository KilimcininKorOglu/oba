package storage

import (
	"path/filepath"
	"slices"
	"testing"
	"time"

	"github.com/KilimcininKorOglu/oba/internal/testutil"
)

func newTestCheckpointManager(t *testing.T) *CheckpointManager {
	t.Helper()
	dir := t.TempDir()
	wal, err := OpenWAL(filepath.Join(dir, "test.wal"))
	if err != nil {
		t.Fatalf("OpenWAL: %v", err)
	}
	t.Cleanup(func() { testutil.Close(t, wal) })
	pm, err := OpenPageManager(filepath.Join(dir, "test.db"), DefaultOptions())
	if err != nil {
		t.Fatalf("OpenPageManager: %v", err)
	}
	t.Cleanup(func() { testutil.Close(t, pm) })
	return NewCheckpointManager(wal, pm)
}

func TestCheckpointDataSerialize(t *testing.T) {
	data := &CheckpointData{
		Timestamp:    time.Now(),
		LastLSN:      100,
		ActiveTxIDs:  []uint64{1, 2, 3},
		DirtyPageIDs: []PageID{10, 20, 30},
	}

	got := &CheckpointData{}
	if err := got.Deserialize(data.Serialize()); err != nil {
		t.Fatalf("Deserialize: %v", err)
	}
	if !got.Timestamp.Equal(data.Timestamp) || got.LastLSN != data.LastLSN {
		t.Errorf("got time %v LSN %d, want %v and %d", got.Timestamp, got.LastLSN, data.Timestamp, data.LastLSN)
	}
	if !slices.Equal(got.ActiveTxIDs, data.ActiveTxIDs) || !slices.Equal(got.DirtyPageIDs, data.DirtyPageIDs) {
		t.Errorf("got transactions %v pages %v, want %v and %v",
			got.ActiveTxIDs, got.DirtyPageIDs, data.ActiveTxIDs, data.DirtyPageIDs)
	}
}

func TestCheckpointDataDeserializeInvalid(t *testing.T) {
	if err := new(CheckpointData).Deserialize([]byte{1, 2, 3}); err != ErrInvalidCheckpoint {
		t.Errorf("Deserialize = %v, want ErrInvalidCheckpoint", err)
	}
}

func TestCheckpointManagerSetters(t *testing.T) {
	cm := newTestCheckpointManager(t)
	if got := cm.GetCheckpointInterval(); got != 5*time.Minute {
		t.Errorf("default interval = %v, want 5m", got)
	}
	cm.SetCheckpointInterval(10 * time.Minute)
	if got := cm.GetCheckpointInterval(); got != 10*time.Minute {
		t.Errorf("interval = %v, want 10m", got)
	}
}

func TestCheckpoint(t *testing.T) {
	cm := newTestCheckpointManager(t)
	cm.SetBufferPool(NewBufferPool(16, PageSize))
	if err := cm.Checkpoint(); err != nil {
		t.Fatalf("Checkpoint: %v", err)
	}
	if cm.LastCheckpointLSN() == 0 {
		t.Error("LastCheckpointLSN = 0 after a checkpoint")
	}
	if cm.LastCheckpointTime().IsZero() {
		t.Error("LastCheckpointTime is not set after a checkpoint")
	}
}

func TestCheckpointInProgress(t *testing.T) {
	cm := newTestCheckpointManager(t)
	cm.mu.Lock()
	cm.inProgress = true
	cm.mu.Unlock()

	if err := cm.Checkpoint(); err != ErrCheckpointInProgress {
		t.Errorf("Checkpoint = %v, want ErrCheckpointInProgress", err)
	}
	if !cm.IsInProgress() {
		t.Error("IsInProgress = false")
	}
}

func TestShouldCheckpoint(t *testing.T) {
	cm := newTestCheckpointManager(t)
	if !cm.ShouldCheckpoint() {
		t.Error("ShouldCheckpoint = false without an earlier checkpoint")
	}
	testutil.NoError(t, cm.Checkpoint())
	cm.SetCheckpointInterval(time.Hour)
	if cm.ShouldCheckpoint() {
		t.Error("ShouldCheckpoint = true directly after a checkpoint")
	}
}

func TestTruncateWAL(t *testing.T) {
	cm := newTestCheckpointManager(t)
	if err := cm.TruncateWAL(); err != ErrNoActiveCheckpoint {
		t.Errorf("TruncateWAL = %v, want ErrNoActiveCheckpoint", err)
	}
	testutil.NoError(t, cm.Checkpoint())
	if err := cm.TruncateWAL(); err != nil {
		t.Errorf("TruncateWAL: %v", err)
	}
}

// A checkpoint record must name the transactions that were open.
func TestCheckpointRecordsActiveTx(t *testing.T) {
	cm := newTestCheckpointManager(t)
	want := []uint64{100, 200, 300}
	cm.SetActiveTxCallback(func() []uint64 { return want })
	testutil.NoError(t, cm.Checkpoint())

	iter := cm.wal.Iterator(1)
	for iter.Next() {
		record := testutil.Must(iter.Record())(t)
		if record.Type != WALCheckpoint {
			continue
		}
		data, err := ParseCheckpointRecord(record)
		if err != nil {
			t.Fatalf("ParseCheckpointRecord: %v", err)
		}
		if !slices.Equal(data.ActiveTxIDs, want) {
			t.Errorf("ActiveTxIDs = %v, want %v", data.ActiveTxIDs, want)
		}
		return
	}
	t.Errorf("the WAL has no checkpoint record, error %v", iter.Error())
}

func TestParseCheckpointRecordInvalid(t *testing.T) {
	for _, recordType := range []WALType{WALBegin, WALCheckpoint} { // The second one has no data.
		if _, err := ParseCheckpointRecord(NewWALRecord(1, 0, recordType)); err != ErrInvalidCheckpoint {
			t.Errorf("type %v: ParseCheckpointRecord = %v, want ErrInvalidCheckpoint", recordType, err)
		}
	}
}
