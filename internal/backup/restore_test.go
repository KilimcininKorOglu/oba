// Package backup provides backup and restore functionality for ObaDB.
package backup

import (
	"bytes"
	"fmt"
	"os"
	"path/filepath"
	"testing"

	"github.com/KilimcininKorOglu/oba/internal/storage"
	"github.com/KilimcininKorOglu/oba/internal/testutil"
)

// checkRestoredPages checks that each page in the restored database holds want.
func checkRestoredPages(t *testing.T, dir string, ids []storage.PageID, want []byte) {
	t.Helper()
	data := testutil.Must(os.ReadFile(filepath.Join(dir, "data.oba")))(t)
	for _, id := range ids {
		start := int(id) * storage.PageSize
		if len(data) < start+storage.PageSize {
			t.Errorf("page %d is missing", id)
			continue
		}
		if !bytes.Contains(data[start:start+storage.PageSize], want) {
			t.Errorf("page %d does not hold %q", id, want)
		}
	}
}

// TestRestoreOptionsValidation tests the RestoreOptions validation for RestoreManager.
func TestRestoreOptionsValidation(t *testing.T) {
	tests := []struct {
		name    string
		opts    RestoreOptions
		wantErr bool
	}{
		{"valid options", RestoreOptions{InputPath: "/tmp/backup.oba", Verify: true, DataDir: "/tmp/data"}, false},
		{"empty input path", RestoreOptions{DataDir: "/tmp/data"}, true},
		{"valid without data dir", RestoreOptions{InputPath: "/tmp/backup.oba"}, false},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if err := tt.opts.Validate(); (err != nil) != tt.wantErr {
				t.Errorf("Validate() error = %v, wantErr %v", err, tt.wantErr)
			}
		})
	}
}

// TestRestoreManager tests the data directory of the RestoreManager.
func TestRestoreManager(t *testing.T) {
	rm := NewRestoreManager("/tmp/data")
	testutil.Equal(t, "DataDir", rm.DataDir(), "/tmp/data")
	rm.SetDataDir("/new/path")
	testutil.Equal(t, "DataDir after SetDataDir", rm.DataDir(), "/new/path")
}

// TestFullBackupRestore checks that every page comes back, for plain and
// compressed backups, with and without verification.
func TestFullBackupRestore(t *testing.T) {
	const text = "Test data for restore verification - this is important data!"
	db := newTestDB(t)
	ids := db.change(t, 5, text)

	for _, compress := range []bool{false, true} {
		path, backup := db.backUpFull(t, fmt.Sprintf("full_%t.oba", compress), compress)
		for _, verify := range []bool{false, true} {
			t.Run(fmt.Sprintf("compress=%t verify=%t", compress, verify), func(t *testing.T) {
				dir := filepath.Join(t.TempDir(), "restored")

				stats := testutil.Must(NewRestoreManager("").Restore(&RestoreOptions{InputPath: path, Verify: verify, DataDir: dir}))(t)

				testutil.Equal(t, "TotalPages", stats.TotalPages, backup.TotalPages)
				testutil.Equal(t, "BackupType", stats.BackupType, "full")
				testutil.Equal(t, "has a duration", stats.Duration > 0, true)
				checkRestoredPages(t, dir, ids, []byte(text))
			})
		}
	}
}

// TestGetBackupType tests backup type detection.
func TestGetBackupType(t *testing.T) {
	db := newTestDB(t)
	fullPath, _ := db.backUpFull(t, "full.oba", false)
	db.change(t, 1, "test")
	incrPath, _ := db.backUpChanges(t, "incr.oba", false)
	unknownPath := filepath.Join(t.TempDir(), "unknown.oba")
	testutil.NoError(t, os.WriteFile(unknownPath, []byte("XXXX"), 0o600))

	tests := []struct {
		path, want string
		err        error
	}{
		{fullPath, "full", nil},
		{incrPath, "incremental", nil},
		{unknownPath, "", ErrUnknownBackupType},
	}
	for _, tt := range tests {
		got, err := NewRestoreManager("").GetBackupType(tt.path)
		testutil.Equal(t, "type of "+filepath.Base(tt.path), got, tt.want)
		testutil.Equal(t, "error of "+filepath.Base(tt.path), err, tt.err)
	}
}

// A damaged backup fails its verification, and a restore with verification
// writes nothing from it.
func TestDamagedBackupIsRefused(t *testing.T) {
	db := newTestDB(t)
	db.change(t, 3, "data")
	path, _ := db.backUpFull(t, "full.oba", false)
	damaged := damage(t, path, BackupHeaderSize+50)
	dir := t.TempDir()
	rm := NewRestoreManager(dir)

	testutil.NoError(t, rm.VerifyBackup(path))
	if err := rm.VerifyBackup(damaged); err == nil {
		t.Error("VerifyBackup() accepted a damaged backup")
	}
	if _, err := rm.Restore(&RestoreOptions{InputPath: damaged, Verify: true}); err == nil {
		t.Error("Restore() accepted a damaged backup")
	}
	checkDirContent(t, dir, nil)
}

// TestGetBackupInfo tests getting backup information.
func TestGetBackupInfo(t *testing.T) {
	path, _ := newTestDB(t).backUpFull(t, "full.oba", false)

	header, ok := testutil.Must(NewRestoreManager("").GetBackupInfo(path))(t).(*BackupHeader)
	if !ok {
		t.Fatal("GetBackupInfo() did not return *BackupHeader")
	}
	testutil.Equal(t, "Magic", header.Magic, BackupMagic)
	testutil.Equal(t, "Version", header.Version, BackupVersion)
}

// CleanDataDir deletes the database files and keeps every other file.
func TestCleanDataDir(t *testing.T) {
	dir := writeTestFiles(t, t.TempDir(), map[string]string{
		"data.oba": "test", "index.oba": "test", "wal.oba": "test", "consensus.log": "test", "other.txt": "keep",
	})

	testutil.NoError(t, NewRestoreManager(dir).CleanDataDir())

	checkDirContent(t, dir, map[string]string{"other.txt": "keep"})
}

func TestCleanDataDirWithoutDirectory(t *testing.T) {
	testutil.NoError(t, NewRestoreManager(filepath.Join(t.TempDir(), "missing")).CleanDataDir())
	testutil.Equal(t, "error for an empty path", NewRestoreManager("").CleanDataDir(), ErrDataDirEmpty)
}

// TestRestoreEmptyDataDir tests restore with empty data directory.
func TestRestoreEmptyDataDir(t *testing.T) {
	path, _ := newTestDB(t).backUpFull(t, "full.oba", false)

	_, err := NewRestoreManager("").Restore(&RestoreOptions{InputPath: path})

	testutil.Equal(t, "error", err, ErrDataDirEmpty)
}

// TestDatabaseUsableAfterRestore checks that a restored database can be read and
// written.
func TestDatabaseUsableAfterRestore(t *testing.T) {
	db := newTestDB(t)
	texts := make(map[storage.PageID]string)
	for i := range 10 {
		text := fmt.Sprintf("Page data %c - unique content for verification", 'A'+i)
		texts[db.change(t, 1, text)[0]] = text
	}
	path, _ := db.backUpFull(t, "full.oba", false)
	dir := t.TempDir()
	testutil.Must(NewRestoreManager(dir).Restore(&RestoreOptions{InputPath: path, Verify: true}))(t)

	restored := testutil.Must(storage.OpenPageManager(filepath.Join(dir, "data.oba"), storage.Options{PageSize: storage.PageSize}))(t)
	defer testutil.Close(t, restored)

	for id, text := range texts {
		testutil.Equal(t, "page text", string(testutil.Must(restored.ReadPage(id))(t).Data[:len(text)]), text)
	}
	page := testutil.Must(restored.ReadPage(testutil.Must(restored.AllocatePage(storage.PageTypeData))(t)))(t)
	copy(page.Data, "New data after restore")
	testutil.NoError(t, restored.WritePage(page))
	testutil.NoError(t, restored.Sync())
}
