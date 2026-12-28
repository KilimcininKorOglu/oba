// Package backup provides backup and restore functionality for ObaDB.
package backup

import (
	"cmp"
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"math"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/KilimcininKorOglu/oba/internal/fsutil"
	"github.com/KilimcininKorOglu/oba/internal/replica"
	"github.com/KilimcininKorOglu/oba/internal/storage"
)

// Restore errors.
var (
	ErrDataDirEmpty       = errors.New("data directory is empty")
	ErrUnknownBackupType  = errors.New("unknown backup format")
	ErrInvalidBackupChain = errors.New("invalid backup chain: LSN mismatch")
	ErrNoBackupsToRestore = errors.New("no backups to restore")
)

// Backup types.
const (
	backupTypeFull        = "full"
	backupTypeIncremental = "incremental"
)

// dataFileName is the name of the main database file.
const dataFileName = "data.oba"

// RestoreStats contains statistics about a restore operation.
type RestoreStats struct {
	// TotalPages is the total number of pages restored.
	TotalPages uint64

	// TotalBytes is the total size of restored data in bytes.
	TotalBytes int64

	// Duration is the time taken to complete the restore.
	Duration time.Duration

	// BackupType indicates the type of backup restored ("full" or "incremental").
	BackupType string

	// BackupsApplied is the number of backup files applied (for chain restore).
	BackupsApplied int
}

// RestoreManager manages database restore operations.
type RestoreManager struct {
	dataDir string
}

// NewRestoreManager creates a new RestoreManager with the given data directory.
func NewRestoreManager(dataDir string) *RestoreManager {
	return &RestoreManager{
		dataDir: dataDir,
	}
}

// targetDir returns the directory a restore writes to.
func (rm *RestoreManager) targetDir(opts *RestoreOptions) (string, error) {
	dir := cmp.Or(opts.DataDir, rm.dataDir)
	if dir == "" {
		return "", ErrDataDirEmpty
	}
	return dir, nil
}

// Restore restores a database from a backup file.
// It automatically detects the backup type (full or incremental) and
// performs the appropriate restore operation. The files in the data directory
// change only after the whole backup was read.
func (rm *RestoreManager) Restore(opts *RestoreOptions) (stats *RestoreStats, err error) {
	if err := opts.Validate(); err != nil {
		return nil, err
	}
	dataDir, err := rm.targetDir(opts)
	if err != nil {
		return nil, err
	}

	in, err := os.Open(opts.InputPath)
	if err != nil {
		return nil, fmt.Errorf("%w: %w", ErrRestoreFailed, err)
	}
	defer fsutil.CloseInto(&err, in)

	backupType, err := detectBackupType(in)
	if err != nil {
		return nil, fmt.Errorf("%w: %w", ErrRestoreFailed, err)
	}

	startTime := time.Now()
	stats = &RestoreStats{BackupType: backupType, BackupsApplied: 1}
	restore := restoreFull
	if backupType == backupTypeIncremental {
		restore = restoreIncremental
	}
	if err := restore(in, opts.Verify, dataDir, stats); err != nil {
		return nil, fmt.Errorf("%w: %w", ErrRestoreFailed, err)
	}
	stats.Duration = time.Since(startTime)
	return stats, nil
}

// detectBackupType returns the backup type that the magic number of in names.
func detectBackupType(in io.Reader) (string, error) {
	var magic [4]byte
	if _, err := io.ReadFull(in, magic[:]); err != nil {
		return "", fmt.Errorf("read magic: %w", err)
	}
	switch magic {
	case BackupMagic:
		return backupTypeFull, nil
	case IncrementalMagic:
		return backupTypeIncremental, nil
	default:
		return "", ErrUnknownBackupType
	}
}

// restoreFull restores from a full backup file.
func restoreFull(in io.ReadSeeker, verify bool, dataDir string, stats *RestoreStats) error {
	header := &BackupHeader{}
	if err := readHeader(in, BackupHeaderSize, header); err != nil {
		return err
	}
	reader, err := header.data().open(in, verify)
	if err != nil {
		return err
	}
	if err := fsutil.MkdirAll(dataDir); err != nil {
		return err
	}
	if header.IsMultiFile() {
		return restoreStorageFiles(reader, dataDir, stats)
	}
	return writeDataFile(dataDir, func(out *os.File) error {
		return restorePages(out, reader, header, stats)
	})
}

// markPath returns the path of the file that tells the next start that the
// replicated log in the directory belongs to the data from before.
func markPath(dataDir string) string { return filepath.Join(dataDir, replica.RestoredFileName) }

// writeDataFile replaces the main database file.
func writeDataFile(dataDir string, write func(out *os.File) error) error {
	if err := fsutil.WriteFileFunc(filepath.Join(dataDir, dataFileName), write); err != nil {
		return err
	}
	return fsutil.WriteFile(markPath(dataDir))
}

// restorePages writes a database file with the pages in r to out.
func restorePages(out io.Writer, r io.Reader, header *BackupHeader, stats *RestoreStats) error {
	if err := checkPageSize(header.PageSize); err != nil {
		return err
	}

	fileHeader := storage.NewFileHeader()
	fileHeader.PageSize = header.PageSize
	fileHeader.TotalPages = header.TotalPages
	headerBytes, err := fileHeader.Serialize()
	if err != nil {
		return err
	}
	if _, err := out.Write(headerBytes); err != nil {
		return err
	}

	return readRecords(r, storage.PageSize, func(page []byte) error {
		if _, err := out.Write(page); err != nil {
			return err
		}
		stats.TotalPages++
		stats.TotalBytes += int64(len(page))
		return nil
	})
}

// restoreIncremental restores from an incremental backup file.
// This requires an existing database to apply the incremental changes to.
func restoreIncremental(in io.ReadSeeker, verify bool, dataDir string, stats *RestoreStats) error {
	path := filepath.Join(dataDir, dataFileName)
	return writeDataFile(dataDir, func(out *os.File) error {
		if err := copyFile(out, path); err != nil {
			return fmt.Errorf("incremental restore requires an existing database: %w", err)
		}
		return readIncrementalPages(in, verify, func(id storage.PageID, page []byte) error {
			offset, err := pageOffset(id)
			if err != nil {
				return err
			}
			if _, err := out.WriteAt(page, offset); err != nil {
				return fmt.Errorf("write page %d: %w", id, err)
			}
			stats.TotalPages++
			stats.TotalBytes += int64(len(page))
			return nil
		})
	})
}

// pageOffset returns the position of a page in the database file. The page ID
// comes from the backup file, and page 0 is the file header, which no backup
// holds.
func pageOffset(id storage.PageID) (int64, error) {
	if id == 0 || uint64(id) > math.MaxInt64/storage.PageSize-1 {
		return 0, fmt.Errorf("%w: invalid page ID %d", ErrBackupCorrupted, id)
	}
	return int64(id) * storage.PageSize, nil // #nosec G115 -- checked above
}

// copyFile appends the content of the file at path to out.
func copyFile(out io.Writer, path string) (err error) {
	in, err := os.Open(path) // #nosec G304 -- fixed file name in the operator's data directory
	if err != nil {
		return err
	}
	defer fsutil.CloseInto(&err, in)
	_, err = io.Copy(out, in)
	return err
}

// RestoreChain restores from a full backup and applies a sequence of incremental backups.
// The backups slice should contain paths to backup files in order:
// first the full backup, then incremental backups in chronological order.
func (rm *RestoreManager) RestoreChain(backups []string, opts *RestoreOptions) (*RestoreStats, error) {
	if len(backups) == 0 {
		return nil, ErrNoBackupsToRestore
	}
	dataDir, err := rm.targetDir(opts)
	if err != nil {
		return nil, err
	}
	if err := rm.checkChainTypes(backups); err != nil {
		return nil, err
	}

	startTime := time.Now()
	total := &RestoreStats{BackupType: "chain"}
	for _, path := range backups {
		stats, err := rm.Restore(&RestoreOptions{InputPath: path, Verify: opts.Verify, DataDir: dataDir})
		if err != nil {
			return nil, fmt.Errorf("apply backup %s: %w", path, err)
		}
		total.TotalPages += stats.TotalPages
		total.TotalBytes += stats.TotalBytes
		total.BackupsApplied++
	}
	total.Duration = time.Since(startTime)
	return total, nil
}

// checkChainTypes checks that backups is one full backup followed by
// incremental backups, before a restore changes any file.
func (rm *RestoreManager) checkChainTypes(backups []string) error {
	want := backupTypeFull
	for i, path := range backups {
		backupType, err := rm.GetBackupType(path)
		if err != nil {
			return fmt.Errorf("%w: failed to determine backup type of %s: %w", ErrRestoreFailed, path, err)
		}
		if backupType != want {
			return fmt.Errorf("%w: backup %d in chain must be %s", ErrInvalidBackupChain, i, want)
		}
		want = backupTypeIncremental
	}
	return nil
}

// GetBackupType returns the type of a backup file ("full" or "incremental").
func (rm *RestoreManager) GetBackupType(path string) (backupType string, err error) {
	in, err := os.Open(path) // #nosec G304 -- path is a command-line argument of the operator
	if err != nil {
		return "", err
	}
	defer fsutil.CloseInto(&err, in)

	return detectBackupType(in)
}

// VerifyBackup verifies the integrity of a backup file.
func (rm *RestoreManager) VerifyBackup(path string) (err error) {
	info, err := rm.GetBackupInfo(path)
	if err != nil {
		return err
	}
	in, err := os.Open(path) // #nosec G304 -- path is a command-line argument of the operator
	if err != nil {
		return fmt.Errorf("%w: %w", ErrInvalidBackup, err)
	}
	defer fsutil.CloseInto(&err, in)

	header, ok := info.(interface{ data() backupData })
	if !ok {
		return ErrUnknownBackupType
	}
	return header.data().verify(in)
}

// GetBackupInfo returns the header of a backup file, a *BackupHeader or an
// *IncrementalHeader.
func (rm *RestoreManager) GetBackupInfo(path string) (info any, err error) {
	in, err := os.Open(path) // #nosec G304 -- path is a command-line argument of the operator
	if err != nil {
		return nil, fmt.Errorf("%w: %w", ErrInvalidBackup, err)
	}
	defer fsutil.CloseInto(&err, in)

	backupType, err := detectBackupType(in)
	if err != nil {
		return nil, err
	}

	var header backupHeader = &BackupHeader{}
	size := BackupHeaderSize
	if backupType == backupTypeIncremental {
		header = &IncrementalHeader{}
		size = IncrementalHeaderSize
	}
	if err := readHeader(in, size, header); err != nil {
		return nil, fmt.Errorf("%w: %w", ErrInvalidBackup, err)
	}
	return header, nil
}

// BackupChainInfo contains information about a backup chain.
type BackupChainInfo struct {
	// FullBackup is the path to the full backup.
	FullBackup string

	// IncrementalBackups is the list of incremental backups in order.
	IncrementalBackups []string

	// TotalBackups is the total number of backups in the chain.
	TotalBackups int

	// StartLSN is the LSN of the full backup.
	StartLSN uint64

	// EndLSN is the LSN of the last incremental backup.
	EndLSN uint64

	// IsComplete indicates if the chain is complete (no gaps).
	IsComplete bool
}

// foundBackup is a backup file in a directory with its header.
type foundBackup[H any] struct {
	path   string
	header H
}

// DiscoverBackupChain discovers and validates a backup chain in a directory.
// It finds the full backup and all related incremental backups.
func (rm *RestoreManager) DiscoverBackupChain(dir string) (*BackupChainInfo, error) {
	full, incremental, err := rm.findBackups(dir)
	if err != nil {
		return nil, err
	}
	if len(full) == 0 {
		return nil, ErrNoBaseBackup
	}

	// Use the most recent full backup (by timestamp in header)
	latest := slices.MaxFunc(full, func(a, b foundBackup[*BackupHeader]) int {
		return cmp.Compare(a.header.Timestamp, b.header.Timestamp)
	})
	slices.SortFunc(incremental, func(a, b foundBackup[*IncrementalHeader]) int {
		return cmp.Compare(a.header.BaseLSN, b.header.BaseLSN)
	})

	chain := &BackupChainInfo{
		FullBackup:   latest.path,
		TotalBackups: 1 + len(incremental),
		IsComplete:   true,
	}
	for _, b := range incremental {
		chain.IncrementalBackups = append(chain.IncrementalBackups, b.path)
		chain.EndLSN = b.header.CurrentLSN
	}
	return chain, nil
}

// findBackups returns the full and the incremental backups in dir. It skips
// files that are not a valid backup.
func (rm *RestoreManager) findBackups(dir string) ([]foundBackup[*BackupHeader], []foundBackup[*IncrementalHeader], error) {
	entries, err := os.ReadDir(dir)
	if err != nil {
		return nil, nil, fmt.Errorf("failed to read directory: %w", err)
	}

	var full []foundBackup[*BackupHeader]
	var incremental []foundBackup[*IncrementalHeader]
	for _, entry := range entries {
		if entry.IsDir() {
			continue
		}
		path := filepath.Join(dir, entry.Name())
		info, err := rm.GetBackupInfo(path)
		if err != nil {
			continue // Not a backup file
		}
		switch header := info.(type) {
		case *BackupHeader:
			full = append(full, foundBackup[*BackupHeader]{path, header})
		case *IncrementalHeader:
			incremental = append(incremental, foundBackup[*IncrementalHeader]{path, header})
		}
	}
	return full, incremental, nil
}

// RestoreToPointInTime restores the database to a specific point in time.
// It finds the appropriate full backup and applies incremental backups
// up to the specified timestamp.
func (rm *RestoreManager) RestoreToPointInTime(dir string, targetTime time.Time, opts *RestoreOptions) (*RestoreStats, error) {
	// Discover backup chain
	chainInfo, err := rm.DiscoverBackupChain(dir)
	if err != nil {
		return nil, err
	}

	// Add incremental backups up to target time
	backups := []string{chainInfo.FullBackup}
	for _, path := range chainInfo.IncrementalBackups {
		info, err := rm.GetBackupInfo(path)
		if err != nil {
			return nil, err
		}
		header, ok := info.(*IncrementalHeader)
		if !ok {
			return nil, fmt.Errorf("%w: %s is not an incremental backup", ErrInvalidBackupChain, path)
		}
		if time.Unix(header.Timestamp, 0).After(targetTime) {
			break
		}
		backups = append(backups, path)
	}

	// Restore the chain
	return rm.RestoreChain(backups, opts)
}

// DataDir returns the configured data directory.
func (rm *RestoreManager) DataDir() string {
	return rm.dataDir
}

// SetDataDir sets the data directory.
func (rm *RestoreManager) SetDataDir(dataDir string) {
	rm.dataDir = dataDir
}

// CleanDataDir removes all files in the data directory.
// Use with caution - this is destructive!
func (rm *RestoreManager) CleanDataDir() error {
	if rm.dataDir == "" {
		return ErrDataDirEmpty
	}

	entries, err := os.ReadDir(rm.dataDir)
	if errors.Is(err, os.ErrNotExist) {
		return nil // Nothing to clean
	}
	if err != nil {
		return err
	}

	for _, entry := range entries {
		// Only remove the files of the database. Its log would bring the data back.
		if !strings.HasSuffix(entry.Name(), ".oba") && entry.Name() != replica.LogFileName {
			continue
		}
		if err := os.Remove(filepath.Join(rm.dataDir, entry.Name())); err != nil {
			return err
		}
	}

	return nil
}

// restoreStorageFiles restores the storage files of a multi-file backup. It
// puts them in place together, because the files only fit each other.
func restoreStorageFiles(r io.Reader, dataDir string, stats *RestoreStats) error {
	var count uint32
	if err := binary.Read(r, binary.LittleEndian, &count); err != nil {
		return fmt.Errorf("read file count: %w", err)
	}

	// The mark comes first, so a crash never leaves new data with the old log.
	mark, err := fsutil.Stage(markPath(dataDir))
	if err != nil {
		return err
	}
	staged := []*fsutil.Staged{mark}
	for range count {
		s, size, err := stageStorageFile(r, dataDir)
		if err != nil {
			return errors.Join(err, fsutil.Discard(staged...))
		}
		staged = append(staged, s)
		stats.TotalBytes += size
		stats.TotalPages++
	}
	return fsutil.Commit(staged...)
}

// stageStorageFile reads the next file of a multi-file backup into a staged
// file in dataDir and returns its size.
func stageStorageFile(r io.Reader, dataDir string) (*fsutil.Staged, int64, error) {
	name, size, err := readFileEntry(r)
	if err != nil {
		return nil, 0, err
	}
	s, err := fsutil.Stage(filepath.Join(dataDir, name))
	if err != nil {
		return nil, 0, err
	}
	if _, err := io.CopyN(s, r, size); err != nil {
		return nil, 0, errors.Join(fmt.Errorf("restore %s: %w", name, err), s.Discard())
	}
	return s, size, nil
}

// readFileEntry reads the name and the size of the next file. It accepts only
// the names in StorageFiles, so a backup cannot write outside the data
// directory or to another file in it.
func readFileEntry(r io.Reader) (string, int64, error) {
	var nameLen uint16
	if err := binary.Read(r, binary.LittleEndian, &nameLen); err != nil {
		return "", 0, fmt.Errorf("read file name length: %w", err)
	}
	name := make([]byte, nameLen)
	if _, err := io.ReadFull(r, name); err != nil {
		return "", 0, fmt.Errorf("read file name: %w", err)
	}
	if !slices.Contains(StorageFiles, string(name)) {
		return "", 0, fmt.Errorf("%w: unexpected file name %q", ErrBackupCorrupted, name)
	}
	var size int64
	if err := binary.Read(r, binary.LittleEndian, &size); err != nil {
		return "", 0, fmt.Errorf("read file size: %w", err)
	}
	if size < 0 {
		return "", 0, fmt.Errorf("%w: negative size of file %s", ErrBackupCorrupted, name)
	}
	return string(name), size, nil
}
