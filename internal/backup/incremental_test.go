// Package backup provides backup and restore functionality for ObaDB.
package backup

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"testing"

	"github.com/KilimcininKorOglu/oba/internal/storage"
	"github.com/KilimcininKorOglu/oba/internal/testutil"
)

func TestIncrementalHeaderRoundTrip(t *testing.T) {
	original := NewIncrementalHeader()
	original.PageSize = 4096
	original.BaseLSN = 100
	original.CurrentLSN = 200
	original.PageCount = 50
	original.TotalBytes = 204800
	original.Checksum = 12345
	original.SetCompressed(true)

	buf := testutil.Must(original.Serialize())(t)
	testutil.Equal(t, "header size", len(buf), IncrementalHeaderSize)

	restored := &IncrementalHeader{}
	testutil.NoError(t, restored.Deserialize(buf))
	testutil.Equal(t, "header", *restored, *original)
}

func TestIncrementalHeaderValidate(t *testing.T) {
	tests := []struct {
		name   string
		change func(*IncrementalHeader)
		want   error
	}{
		{"valid", func(*IncrementalHeader) {}, nil},
		{"wrong magic", func(h *IncrementalHeader) { h.Magic = [4]byte{'X', 'X', 'X', 'X'} }, ErrInvalidIncrementalMagic},
		{"version zero", func(h *IncrementalHeader) { h.Version = 0 }, ErrUnsupportedFormat},
		{"newer version", func(h *IncrementalHeader) { h.Version = BackupVersion + 1 }, ErrUnsupportedFormat},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			header := NewIncrementalHeader()
			tt.change(header)
			testutil.Equal(t, "error", header.Validate(), tt.want)
		})
	}
}

func TestIncrementalHeaderCompressedFlag(t *testing.T) {
	header := NewIncrementalHeader()
	testutil.Equal(t, "IsCompressed at first", header.IsCompressed(), false)
	for _, compressed := range []bool{true, false} {
		header.SetCompressed(compressed)
		testutil.Equal(t, "IsCompressed", header.IsCompressed(), compressed)
	}
}

// TestIncrementalMagic tests the incremental backup magic number.
func TestIncrementalMagic(t *testing.T) {
	testutil.Equal(t, "IncrementalMagic", IncrementalMagic, [4]byte{'O', 'B', 'A', 'I'})
}

func TestBackupMetadataRoundTrip(t *testing.T) {
	db := newTestDB(t)
	want := BackupMetadata{LastBackupLSN: 67890, BackupType: "incremental", BackupPath: "/backup/incr.oba"}

	testutil.NoError(t, db.incremental.writeLastBackupLSN(want.LastBackupLSN, want.BackupType, want.BackupPath))

	testutil.Equal(t, "last LSN", testutil.Must(db.incremental.readLastBackupLSN())(t), want.LastBackupLSN)
	info := *testutil.Must(db.incremental.GetLastBackupInfo())(t)
	if info.LastBackupTime == 0 {
		t.Error("LastBackupTime should not be 0")
	}
	want.LastBackupTime = info.LastBackupTime
	testutil.Equal(t, "metadata", info, want)
}

func TestBackupMetadataNotFound(t *testing.T) {
	_, err := newTestDB(t).incremental.readLastBackupLSN()
	testutil.Equal(t, "error", err, ErrMetadataNotFound)
}

func TestIncrementalBackupRefusals(t *testing.T) {
	db := newTestDB(t)
	tests := []struct {
		name    string
		manager *IncrementalBackupManager
		want    error
	}{
		{"no page manager", NewIncrementalBackupManager(nil, db.wal, db.dir), ErrNilPageManager},
		{"no WAL", NewIncrementalBackupManager(db.pages, nil, db.dir), ErrWALNotAvailable},
		{"no base backup", db.incremental, ErrNoBaseBackup},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			path := filepath.Join(t.TempDir(), "backup.oba")
			_, err := tt.manager.IncrementalBackup(&BackupOptions{OutputPath: path, Format: FormatNative})
			if !errors.Is(err, tt.want) {
				t.Errorf("error = %v, want %v", err, tt.want)
			}
			if _, err := os.Stat(path); !os.IsNotExist(err) {
				t.Errorf("stat of the refused backup = %v, want no file", err)
			}
		})
	}
}

// An incremental backup holds the pages changed since the backup before it.
func TestIncrementalBackup(t *testing.T) {
	for _, compress := range []bool{false, true} {
		t.Run(fmt.Sprintf("compress=%t", compress), func(t *testing.T) {
			db := newTestDB(t)
			db.change(t, 2, "before the full backup")
			db.backUpFull(t, "full.oba", false)
			baseLSN := db.wal.CurrentLSN()
			db.change(t, 3, "after the full backup")

			path, stats := db.backUpChanges(t, "incr.oba", compress)

			testutil.Equal(t, "TotalPages", stats.TotalPages, 3)
			testutil.Equal(t, "has a duration", stats.Duration > 0, true)
			testutil.Equal(t, "counts compressed bytes", stats.CompressedBytes > 0, compress)

			header := testutil.Must(db.incremental.GetIncrementalBackupInfo(path))(t)
			testutil.Equal(t, "Magic", header.Magic, IncrementalMagic)
			testutil.Equal(t, "BaseLSN", header.BaseLSN, baseLSN)
			testutil.Equal(t, "PageCount", header.PageCount, 3)
			testutil.Equal(t, "IsCompressed", header.IsCompressed(), compress)
		})
	}
}

func TestIncrementalBackupWithoutChanges(t *testing.T) {
	db := newTestDB(t)
	db.change(t, 1, "before the full backup")
	db.backUpFull(t, "full.oba", false)

	_, stats := db.backUpChanges(t, "incr.oba", false)

	testutil.Equal(t, "TotalPages", stats.TotalPages, 0)
}

func TestIncrementalRestore(t *testing.T) {
	const text = "Test data for restore verification"
	source := newTestDB(t)
	source.backUpFull(t, "full.oba", false)
	ids := source.change(t, 3, text)
	path, _ := source.backUpChanges(t, "incr.oba", false)

	for _, verify := range []bool{false, true} {
		t.Run(fmt.Sprintf("verify=%t", verify), func(t *testing.T) {
			target := newTestDB(t)
			target.change(t, len(ids), "old")

			stats := testutil.Must(target.incremental.IncrementalRestore(&RestoreOptions{
				InputPath: path,
				Format:    FormatNative,
				Verify:    verify,
			}))(t)

			testutil.Equal(t, "TotalPages", stats.TotalPages, uint64(len(ids)))
			for _, id := range ids {
				page := testutil.Must(target.pages.ReadPage(id))(t)
				testutil.Equal(t, "page text", string(page.Data[:len(text)]), text)
			}
		})
	}
}

func TestVerifyIncrementalBackup(t *testing.T) {
	db := newTestDB(t)
	db.backUpFull(t, "full.oba", false)
	db.change(t, 1, "verify test")
	path, _ := db.backUpChanges(t, "incr.oba", false)

	testutil.NoError(t, db.incremental.VerifyIncrementalBackup(path))
	if err := db.incremental.VerifyIncrementalBackup(damage(t, path, IncrementalHeaderSize+50)); err == nil {
		t.Error("VerifyIncrementalBackup() accepted a damaged backup")
	}
}

func TestIncrementalBackupSizeSmallerThanFull(t *testing.T) {
	db := newTestDB(t)
	db.change(t, 20, "Existing data that should not be in incremental backup")
	fullPath, fullStats := db.backUpFull(t, "full.oba", false)
	db.change(t, 3, "new data")

	incrPath, incrStats := db.backUpChanges(t, "incr.oba", false)

	fullSize := testutil.Must(os.Stat(fullPath))(t).Size()
	incrSize := testutil.Must(os.Stat(incrPath))(t).Size()
	if incrSize >= fullSize {
		t.Errorf("incremental backup has %d bytes, want fewer than the %d of the full backup", incrSize, fullSize)
	}
	if incrStats.TotalPages >= fullStats.TotalPages {
		t.Errorf("incremental backup has %d pages, want fewer than the %d of the full backup",
			incrStats.TotalPages, fullStats.TotalPages)
	}
}

// Each incremental backup starts where the one before it ends.
func TestIncrementalBackupChain(t *testing.T) {
	db := newTestDB(t)
	db.backUpFull(t, "full.oba", false)
	previousLSN := db.wal.CurrentLSN()

	for i := range 3 {
		db.change(t, 1, "chain data")
		path, stats := db.backUpChanges(t, fmt.Sprintf("incr_%d.oba", i), false)
		testutil.Equal(t, "TotalPages", stats.TotalPages, 1)

		info := testutil.Must(db.incremental.GetLastBackupInfo())(t)
		testutil.Equal(t, "BackupType", info.BackupType, "incremental")
		testutil.Equal(t, "BackupPath", info.BackupPath, path)

		header := testutil.Must(db.incremental.GetIncrementalBackupInfo(path))(t)
		testutil.Equal(t, "BaseLSN", header.BaseLSN, previousLSN)
		testutil.Equal(t, "LSN moves on", header.CurrentLSN > header.BaseLSN, true)
		previousLSN = header.CurrentLSN
	}
}

// The restore of a full and an incremental backup gives back both states.
func TestIncrementalBackupRestore(t *testing.T) {
	db := newTestDB(t)
	initial := db.change(t, 3, "Initial data for incremental restore test")
	fullPath, _ := db.backUpFull(t, "full.oba", false)
	changed := db.change(t, 2, "Modified data after full backup")
	incrPath, _ := db.backUpChanges(t, "incr.oba", false)

	for _, verify := range []bool{false, true} {
		t.Run(fmt.Sprintf("verify=%t", verify), func(t *testing.T) {
			dir := t.TempDir()
			rm := NewRestoreManager(dir)
			testutil.Must(rm.Restore(&RestoreOptions{InputPath: fullPath, Verify: verify}))(t)

			stats := testutil.Must(rm.Restore(&RestoreOptions{InputPath: incrPath, Verify: verify}))(t)

			testutil.Equal(t, "BackupType", stats.BackupType, "incremental")
			testutil.Equal(t, "TotalPages", stats.TotalPages, 2)
			checkRestoredPages(t, dir, initial, []byte("Initial data for incremental restore test"))
			checkRestoredPages(t, dir, changed, []byte("Modified data after full backup"))
		})
	}
}

func TestRestoreChain(t *testing.T) {
	db := newTestDB(t)
	db.change(t, 3, "Initial chain data")
	fullPath, _ := db.backUpFull(t, "full.oba", false)
	backups := []string{fullPath}
	var changed []storage.PageID
	for i := range 3 {
		changed = append(changed, db.change(t, 1, "incr data")...)
		path, _ := db.backUpChanges(t, fmt.Sprintf("incr_%d.oba", i), false)
		backups = append(backups, path)
	}

	for _, count := range []int{len(backups), 2} {
		t.Run(fmt.Sprintf("%d backups", count), func(t *testing.T) {
			dir := t.TempDir()

			stats := testutil.Must(NewRestoreManager(dir).RestoreChain(backups[:count], &RestoreOptions{}))(t)

			testutil.Equal(t, "BackupsApplied", stats.BackupsApplied, count)
			testutil.Equal(t, "BackupType", stats.BackupType, "chain")
			checkRestoredPages(t, dir, changed[:count-1], []byte("incr data"))
		})
	}

	t.Run("no backups", func(t *testing.T) {
		_, err := NewRestoreManager(t.TempDir()).RestoreChain(nil, &RestoreOptions{})
		testutil.Equal(t, "error", err, ErrNoBackupsToRestore)
	})
}
