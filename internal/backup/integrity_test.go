package backup

import (
	"bytes"
	"encoding/binary"
	"errors"
	"io"
	"os"
	"path/filepath"
	"testing"

	"github.com/KilimcininKorOglu/oba/internal/replica"
	"github.com/KilimcininKorOglu/oba/internal/storage"
)

// writeTestFiles writes the files in dir and returns dir.
func writeTestFiles(t *testing.T, dir string, files map[string]string) string {
	t.Helper()
	for name, content := range files {
		if err := os.WriteFile(filepath.Join(dir, name), []byte(content), 0o600); err != nil {
			t.Fatalf("write %s: %v", name, err)
		}
	}
	return dir
}

// checkDirContent checks that dir holds exactly the files.
func checkDirContent(t *testing.T, dir string, want map[string]string) {
	t.Helper()
	entries, err := os.ReadDir(dir)
	if err != nil {
		t.Fatalf("read %s: %v", dir, err)
	}
	if len(entries) != len(want) {
		t.Errorf("directory holds %v, want %d files", entries, len(want))
	}
	for name, content := range want {
		got, err := os.ReadFile(filepath.Join(dir, name))
		if err != nil {
			t.Fatalf("read %s: %v", name, err)
		}
		if string(got) != content {
			t.Errorf("%s changed: got %d bytes, want %d", name, len(got), len(content))
		}
	}
}

func newTestFiles() map[string]string {
	return map[string]string{
		"data.oba":  string(bytes.Repeat([]byte("data"), 5000)),
		"index.oba": string(bytes.Repeat([]byte("index"), 3000)),
		"wal.oba":   "wal",
	}
}

func oldTestFiles() map[string]string {
	return map[string]string{"data.oba": "old data", "index.oba": "old index", "wal.oba": "old wal"}
}

// backUpDirectory backs up newTestFiles and returns the path of the backup.
func backUpDirectory(t *testing.T, compress bool) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), "backup.bak")
	opts := &BackupOptions{
		OutputPath: path,
		DataDir:    writeTestFiles(t, t.TempDir(), newTestFiles()),
		Compress:   compress,
	}
	stats, err := NewBackupManager(nil).Backup(opts)
	if err != nil {
		t.Fatalf("Backup: %v", err)
	}
	if want := uint64(len(newTestFiles())); stats.TotalPages != want {
		t.Errorf("Backup() reports %d files, want %d", stats.TotalPages, want)
	}
	return path
}

// changeFile replaces the content of the file at path with change(content).
func changeFile(t *testing.T, path string, change func([]byte) []byte) {
	t.Helper()
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("read %s: %v", path, err)
	}
	if err := os.WriteFile(path, change(data), 0o600); err != nil {
		t.Fatalf("write %s: %v", path, err)
	}
}

func eachCompression(t *testing.T, test func(t *testing.T, compress bool)) {
	t.Run("plain", func(t *testing.T) { test(t, false) })
	t.Run("compressed", func(t *testing.T) { test(t, true) })
}

func TestDirectoryBackupVerifiesAndRestores(t *testing.T) {
	eachCompression(t, func(t *testing.T, compress bool) {
		path := backUpDirectory(t, compress)
		if err := NewBackupManager(nil).VerifyBackup(path); err != nil {
			t.Errorf("BackupManager.VerifyBackup: %v", err)
		}
		dir := writeTestFiles(t, t.TempDir(), oldTestFiles())
		rm := NewRestoreManager(dir)
		if err := rm.VerifyBackup(path); err != nil {
			t.Errorf("RestoreManager.VerifyBackup: %v", err)
		}
		if _, err := rm.Restore(&RestoreOptions{InputPath: path, Verify: true}); err != nil {
			t.Fatalf("Restore: %v", err)
		}
		want := newTestFiles()
		want[replica.RestoredFileName] = "" // It tells the next start to drop the old log.
		checkDirContent(t, dir, want)
	})
}

// checkRefusedRestore checks that a restore fails and changes no file. A want
// other than nil names the error.
func checkRefusedRestore(t *testing.T, path string, verify bool, want error) {
	t.Helper()
	dir := writeTestFiles(t, t.TempDir(), oldTestFiles())
	_, err := NewRestoreManager(dir).Restore(&RestoreOptions{InputPath: path, Verify: verify})
	if err == nil || want != nil && !errors.Is(err, want) {
		t.Errorf("Restore() = %v, want an error (%v)", err, want)
	}
	checkDirContent(t, dir, oldTestFiles())
}

func TestRestoreVerifyRefusesDamagedDirectoryBackup(t *testing.T) {
	eachCompression(t, func(t *testing.T, compress bool) {
		path := backUpDirectory(t, compress)
		changeFile(t, path, func(data []byte) []byte {
			data[len(data)/2] ^= 0xFF
			return data
		})
		checkRefusedRestore(t, path, true, ErrChecksumMismatch)
	})
}

func TestRestoreOfCutOffDirectoryBackupKeepsFiles(t *testing.T) {
	eachCompression(t, func(t *testing.T, compress bool) {
		path := backUpDirectory(t, compress)
		changeFile(t, path, func(data []byte) []byte { return data[:len(data)-10] })
		checkRefusedRestore(t, path, false, nil)
	})
}

// writeFileEntryBackup writes a multi-file backup with one crafted file entry.
func writeFileEntryBackup(t *testing.T, name string, size int64) string {
	t.Helper()
	header := NewBackupHeader()
	header.SetMultiFile(true)
	buf, err := header.Serialize()
	if err != nil {
		t.Fatalf("Serialize: %v", err)
	}
	for _, field := range []any{uint32(1), uint16(len(name)), []byte(name), size, []byte("payload")} {
		if buf, err = binary.Append(buf, binary.LittleEndian, field); err != nil {
			t.Fatalf("append field: %v", err)
		}
	}
	path := filepath.Join(t.TempDir(), "crafted.bak")
	if err := os.WriteFile(path, buf, 0o600); err != nil {
		t.Fatalf("write backup: %v", err)
	}
	return path
}

func TestRestoreRefusesCraftedFileEntry(t *testing.T) {
	entries := map[string]struct {
		name string
		size int64
	}{
		"parent directory": {"../data.oba", 7},
		"absolute path":    {"/tmp/data.oba", 7},
		"foreign file":     {"term.dat", 7},
		"empty name":       {"", 7},
		"negative size":    {"data.oba", -1},
		"oversized":        {"data.oba", 1 << 40},
	}
	for name, entry := range entries {
		t.Run(name, func(t *testing.T) {
			checkRefusedRestore(t, writeFileEntryBackup(t, entry.name, entry.size), false, nil)
		})
	}
}

func TestFailedBackupKeepsExistingFile(t *testing.T) {
	dataDir := t.TempDir()
	// A directory in place of the data file cannot be read as a file.
	if err := os.Mkdir(filepath.Join(dataDir, "data.oba"), 0o700); err != nil {
		t.Fatalf("mkdir: %v", err)
	}
	old := map[string]string{"backup.bak": "old backup"}
	dir := writeTestFiles(t, t.TempDir(), old)
	opts := &BackupOptions{OutputPath: filepath.Join(dir, "backup.bak"), DataDir: dataDir}
	if _, err := NewBackupManager(nil).Backup(opts); err == nil {
		t.Error("Backup() = nil, want an error")
	}
	checkDirContent(t, dir, old)
}

// openTestPages returns a page manager and the path of its file.
func openTestPages(t *testing.T) (*storage.PageManager, string) {
	t.Helper()
	path := filepath.Join(t.TempDir(), "data.oba")
	pm, err := storage.OpenPageManager(path, storage.DefaultOptions())
	if err != nil {
		t.Fatalf("OpenPageManager: %v", err)
	}
	t.Cleanup(func() {
		if err := pm.Close(); err != nil {
			t.Errorf("close page manager: %v", err)
		}
	})
	return pm, path
}

// A restore finds pages by position, so a page that is left out moves every
// later page.
func TestFullBackupFailsOnUnreadablePage(t *testing.T) {
	pm, path := openTestPages(t)
	if err := os.Truncate(path, 2*storage.PageSize); err != nil {
		t.Fatalf("truncate: %v", err)
	}
	dir := t.TempDir()
	if _, err := NewBackupManager(pm).Backup(&BackupOptions{OutputPath: filepath.Join(dir, "full.bak")}); err == nil {
		t.Error("Backup() = nil, want an error")
	}
	checkDirContent(t, dir, nil)
}

func TestFullRestoreKeepsPageCount(t *testing.T) {
	pm, _ := openTestPages(t)
	want := pm.Stats().TotalPages
	path := filepath.Join(t.TempDir(), "full.bak")
	if _, err := NewBackupManager(pm).Backup(&BackupOptions{OutputPath: path}); err != nil {
		t.Fatalf("Backup: %v", err)
	}

	dir := t.TempDir()
	if _, err := NewRestoreManager(dir).Restore(&RestoreOptions{InputPath: path}); err != nil {
		t.Fatalf("Restore: %v", err)
	}
	restored, err := storage.OpenPageManager(filepath.Join(dir, "data.oba"), storage.Options{})
	if err != nil {
		t.Fatalf("open restored database: %v", err)
	}
	if got := restored.Stats().TotalPages; got != want {
		t.Errorf("restored database has %d pages, want %d", got, want)
	}
	if _, err := restored.ReadPage(storage.PageID(restored.Stats().TotalPages - 1)); err != nil {
		t.Errorf("read last page: %v", err)
	}
	if err := restored.Close(); err != nil {
		t.Errorf("close restored database: %v", err)
	}
}

func TestRestoreRefusesInvalidPageSize(t *testing.T) {
	for _, size := range []uint32{0, 1, 1 << 31} {
		header := NewBackupHeader()
		header.PageSize = size
		buf, err := header.Serialize()
		if err != nil {
			t.Fatalf("Serialize: %v", err)
		}
		path := filepath.Join(t.TempDir(), "crafted.bak")
		if err := os.WriteFile(path, append(buf, "payload"...), 0o600); err != nil {
			t.Fatalf("write backup: %v", err)
		}
		checkRefusedRestore(t, path, false, nil)
	}
}

// newIncrementalManager returns a manager with a full backup on record and one
// changed page in the WAL since then.
func newIncrementalManager(t *testing.T) (*IncrementalBackupManager, *storage.WAL) {
	t.Helper()
	pm, _ := openTestPages(t)
	wal, err := storage.OpenWAL(filepath.Join(t.TempDir(), "wal.oba"))
	if err != nil {
		t.Fatalf("OpenWAL: %v", err)
	}
	ibm := NewIncrementalBackupManager(pm, wal, t.TempDir())
	if err := ibm.RecordFullBackup(wal.CurrentLSN(), "full.bak"); err != nil {
		t.Fatalf("RecordFullBackup: %v", err)
	}
	if _, err := wal.Append(storage.NewWALUpdateRecord(0, 1, 1, 0, nil, []byte("x"))); err != nil {
		t.Fatalf("Append: %v", err)
	}
	return ibm, wal
}

// A backup without the changed pages must not move the start of the next
// incremental backup, or the changes leave the chain for good.
func TestIncrementalBackupFailsWhenWALIsUnreadable(t *testing.T) {
	ibm, wal := newIncrementalManager(t)
	if err := wal.Close(); err != nil {
		t.Fatalf("close WAL: %v", err)
	}
	before, err := ibm.readLastBackupLSN()
	if err != nil {
		t.Fatalf("readLastBackupLSN: %v", err)
	}

	dir := t.TempDir()
	if _, err := ibm.IncrementalBackup(&BackupOptions{OutputPath: filepath.Join(dir, "incr.bak")}); err == nil {
		t.Error("IncrementalBackup() = nil, want the WAL error")
	}
	checkDirContent(t, dir, nil)
	after, err := ibm.readLastBackupLSN()
	if err != nil {
		t.Fatalf("readLastBackupLSN: %v", err)
	}
	if after != before {
		t.Errorf("last backup LSN = %d after the failure, want %d", after, before)
	}
}

// Page 0 is the file header. A backup file that names it, or a page beyond any
// file, must not reach the database.
func TestIncrementalRestoreRefusesInvalidPageID(t *testing.T) {
	for _, id := range []uint64{0, 1 << 62} {
		header := NewIncrementalHeader()
		header.PageSize = storage.PageSize
		header.PageCount = 1
		buf, err := header.Serialize()
		if err != nil {
			t.Fatalf("Serialize: %v", err)
		}
		buf = binary.LittleEndian.AppendUint64(buf, id)
		buf = append(buf, make([]byte, storage.PageSize)...)
		path := filepath.Join(t.TempDir(), "crafted.bak")
		if err := os.WriteFile(path, buf, 0o600); err != nil {
			t.Fatalf("write backup: %v", err)
		}
		checkRefusedRestore(t, path, false, nil)
	}
}

func compressForTest(t *testing.T, data []byte) []byte {
	t.Helper()
	var out bytes.Buffer
	w := NewCompressWriter(&out)
	if _, err := w.Write(data); err != nil {
		t.Fatalf("Write: %v", err)
	}
	if err := w.Close(); err != nil {
		t.Fatalf("Close: %v", err)
	}
	return out.Bytes()
}

func TestDecompressRefusesCutOffData(t *testing.T) {
	stream := compressForTest(t, bytes.Repeat([]byte("abcdefgh"), 100))
	for _, cut := range []int{1, 8, 12, len(stream) - 4} {
		if _, err := io.ReadAll(NewDecompressReader(bytes.NewReader(stream[:len(stream)-cut]))); err == nil {
			t.Errorf("reading a stream without its last %d bytes returned no error", cut)
		}
	}
}

func TestDecompressRefusesInvalidBlock(t *testing.T) {
	blocks := map[string][]byte{
		"literals beyond the block": {8, 0, 0, 0, 2, 0, 0, 0, 0x80, 'a'},
		"match before the start":    {8, 0, 0, 0, 4, 0, 0, 0, 0x10, 'a', 9, 0},
		"wrong original size":       {8, 0, 0, 0, 2, 0, 0, 0, 0x10, 'a'},
		"huge original size":        {0xFF, 0xFF, 0xFF, 0xFF, 1, 0, 0, 0, 0},
		"huge compressed size":      {1, 0, 0, 0, 0xFF, 0xFF, 0xFF, 0x7F, 0},
	}
	for name, block := range blocks {
		t.Run(name, func(t *testing.T) {
			stream := append(block, make([]byte, 8)...)
			if data, err := io.ReadAll(NewDecompressReader(bytes.NewReader(stream))); !errors.Is(err, ErrBackupCorrupted) {
				t.Errorf("got %d bytes and error %v, want ErrBackupCorrupted", len(data), err)
			}
		})
	}
}
