// Package backup provides backup and restore functionality for ObaDB.
package backup

import (
	"bufio"
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"time"

	"github.com/KilimcininKorOglu/oba/internal/fsutil"
	"github.com/KilimcininKorOglu/oba/internal/storage"
)

// BackupManager manages backup and restore operations for ObaDB.
type BackupManager struct {
	pageManager *storage.PageManager
	engine      storage.StorageEngine
}

// NewBackupManager creates a new BackupManager with the given page manager.
func NewBackupManager(pageManager *storage.PageManager) *BackupManager {
	return &BackupManager{
		pageManager: pageManager,
	}
}

// NewBackupManagerWithEngine creates a new BackupManager with a storage engine.
// This is useful for LDIF exports that need access to entries.
func NewBackupManagerWithEngine(pageManager *storage.PageManager, engine storage.StorageEngine) *BackupManager {
	return &BackupManager{
		pageManager: pageManager,
		engine:      engine,
	}
}

// Backup performs a backup operation based on the provided options. A failed
// backup leaves no output file.
func (bm *BackupManager) Backup(opts *BackupOptions) (*BackupStats, error) {
	if err := opts.Validate(); err != nil {
		return nil, err
	}

	// If DataDir is specified, use directory backup
	if opts.DataDir != "" {
		return bm.directoryBackup(opts)
	}

	switch opts.Format {
	case FormatNative:
		return bm.fullBackup(opts)
	case FormatLDIF:
		return bm.ldifBackup(opts)
	default:
		return nil, ErrUnsupportedFormat
	}
}

// fullBackup creates a full native backup of the database.
func (bm *BackupManager) fullBackup(opts *BackupOptions) (*BackupStats, error) {
	if bm.pageManager == nil {
		return nil, ErrNilPageManager
	}

	startTime := time.Now()
	stats := &BackupStats{}

	header := NewBackupHeader()
	header.PageSize = storage.PageSize
	header.TotalPages = bm.pageManager.Stats().TotalPages
	header.SetCompressed(opts.Compress)
	header.SetIncremental(opts.Incremental)

	written, err := backupWriter{
		headerSize: BackupHeaderSize,
		compress:   opts.Compress,
		body: func(w io.Writer) error {
			// Page 0 is the file header
			for id := storage.PageID(1); uint64(id) < header.TotalPages; id++ {
				if err := writePage(w, bm.pageManager, id); err != nil {
					return err
				}
				stats.TotalPages++
			}
			return nil
		},
		header: func(checksum uint32, _ int64) ([]byte, error) {
			header.Checksum = checksum
			return header.Serialize()
		},
	}.write(opts.OutputPath)
	if err != nil {
		return nil, fmt.Errorf("%w: %w", ErrBackupFailed, err)
	}

	stats.TotalBytes = written.fileSize
	stats.CompressedBytes = written.compressedSize
	stats.Duration = time.Since(startTime)
	return stats, nil
}

// writePage writes the page to w. A restore finds a page by its position, so an
// unreadable page must stop the backup.
func writePage(w io.Writer, pm *storage.PageManager, id storage.PageID) error {
	page, err := pm.ReadPage(id)
	if err != nil {
		return err
	}
	data, err := page.Serialize()
	if err != nil {
		return fmt.Errorf("serialize page %d: %w", id, err)
	}
	if _, err := w.Write(data); err != nil {
		return fmt.Errorf("write page %d: %w", id, err)
	}
	return nil
}

// ldifBackup creates an LDIF format backup.
func (bm *BackupManager) ldifBackup(opts *BackupOptions) (*BackupStats, error) {
	if bm.engine == nil {
		return nil, ErrNilEngine
	}

	startTime := time.Now()
	written, err := backupWriter{
		compress: opts.Compress,
		body: func(w io.Writer) error {
			// An empty BaseDN exports all entries
			return NewLDIFExporter(bm.engine).Export(w, opts.BaseDN)
		},
	}.write(opts.OutputPath)
	if err != nil {
		return nil, fmt.Errorf("%w: %w", ErrBackupFailed, err)
	}

	return &BackupStats{
		TotalBytes:      written.fileSize,
		CompressedBytes: written.compressedSize,
		Duration:        time.Since(startTime),
	}, nil
}

// Restore restores a database from a backup file.
func (bm *BackupManager) Restore(opts *RestoreOptions) (*BackupStats, error) {
	if err := opts.Validate(); err != nil {
		return nil, err
	}

	switch opts.Format {
	case FormatNative:
		return bm.fullRestore(opts)
	case FormatLDIF:
		return bm.ldifRestore(opts)
	default:
		return nil, ErrUnsupportedFormat
	}
}

// fullRestore restores from a native backup file.
func (bm *BackupManager) fullRestore(opts *RestoreOptions) (stats *BackupStats, err error) {
	if bm.pageManager == nil {
		return nil, ErrNilPageManager
	}

	startTime := time.Now()
	in, err := os.Open(opts.InputPath)
	if err != nil {
		return nil, fmt.Errorf("%w: %w", ErrRestoreFailed, err)
	}
	defer fsutil.CloseInto(&err, in)

	header := &BackupHeader{}
	if err := readHeader(in, BackupHeaderSize, header); err != nil {
		return nil, fmt.Errorf("%w: %w", ErrRestoreFailed, err)
	}
	if err := checkPageSize(header.PageSize); err != nil {
		return nil, fmt.Errorf("%w: %w", ErrRestoreFailed, err)
	}
	reader, err := header.data().open(in, opts.Verify)
	if err != nil {
		return nil, fmt.Errorf("%w: %w", ErrRestoreFailed, err)
	}

	stats = &BackupStats{EntryCount: header.EntryCount}
	err = readRecords(reader, storage.PageSize, func(record []byte) error {
		if err := restorePage(bm.pageManager, record, nil); err != nil {
			return err
		}
		stats.TotalPages++
		return nil
	})
	if err != nil {
		return nil, fmt.Errorf("%w: %w", ErrRestoreFailed, err)
	}
	if err := bm.pageManager.Sync(); err != nil {
		return nil, fmt.Errorf("%w: %w", ErrRestoreFailed, err)
	}

	stats.Duration = time.Since(startTime)
	return stats, nil
}

// restorePage writes a serialized page to pm, at id when id is not nil and else
// at the ID in the page header.
func restorePage(pm *storage.PageManager, data []byte, id *storage.PageID) error {
	page := &storage.Page{}
	if err := page.Deserialize(data); err != nil {
		return err
	}
	if id != nil {
		page.Header.PageID = *id
	}
	if err := pm.WritePage(page); err != nil {
		return fmt.Errorf("write page %d: %w", page.Header.PageID, err)
	}
	return nil
}

// ldifRestore restores from an LDIF backup file.
func (bm *BackupManager) ldifRestore(opts *RestoreOptions) (stats *BackupStats, err error) {
	if bm.engine == nil {
		return nil, ErrNilEngine
	}

	startTime := time.Now()
	in, err := os.Open(opts.InputPath)
	if err != nil {
		return nil, fmt.Errorf("%w: %w", ErrRestoreFailed, err)
	}
	defer fsutil.CloseInto(&err, in)

	reader, err := ldifReader(in)
	if err != nil {
		return nil, fmt.Errorf("%w: %w", ErrRestoreFailed, err)
	}
	if err := NewLDIFImporter(bm.engine).ImportBatch(reader); err != nil {
		return nil, fmt.Errorf("%w: %w", ErrRestoreFailed, err)
	}
	return &BackupStats{Duration: time.Since(startTime)}, nil
}

// ldifReader returns a reader of the LDIF text in r. Compressed data starts
// with the size of its first block, at most CompressBlockSize. Four characters
// of text always form a larger number.
func ldifReader(r io.Reader) (io.Reader, error) {
	buffered := bufio.NewReader(r)
	start, err := buffered.Peek(4)
	if errors.Is(err, io.EOF) {
		return buffered, nil
	}
	if err != nil {
		return nil, err
	}
	if binary.LittleEndian.Uint32(start) > CompressBlockSize {
		return buffered, nil
	}
	return NewDecompressReader(buffered), nil
}

// VerifyBackup verifies the integrity of a backup file.
func (bm *BackupManager) VerifyBackup(path string) (err error) {
	in, err := os.Open(path) // #nosec G304 -- path is a command-line argument of the operator
	if err != nil {
		return fmt.Errorf("%w: %w", ErrInvalidBackup, err)
	}
	defer fsutil.CloseInto(&err, in)

	header := &BackupHeader{}
	if err := readHeader(in, BackupHeaderSize, header); err != nil {
		return fmt.Errorf("%w: %w", ErrInvalidBackup, err)
	}
	return header.data().verify(in)
}

// GetBackupInfo returns information about a backup file.
func (bm *BackupManager) GetBackupInfo(path string) (header *BackupHeader, err error) {
	in, err := os.Open(path) // #nosec G304 -- path is a command-line argument of the operator
	if err != nil {
		return nil, fmt.Errorf("%w: %w", ErrInvalidBackup, err)
	}
	defer fsutil.CloseInto(&err, in)

	header = &BackupHeader{}
	if err := readHeader(in, BackupHeaderSize, header); err != nil {
		return nil, fmt.Errorf("%w: %w", ErrInvalidBackup, err)
	}
	return header, nil
}

// directoryBackup creates a backup of all storage files in the data directory.
// This includes data.oba, index.oba, and wal.oba files.
func (bm *BackupManager) directoryBackup(opts *BackupOptions) (*BackupStats, error) {
	startTime := time.Now()

	files, err := existingStorageFiles(opts.DataDir)
	if err != nil {
		return nil, fmt.Errorf("%w: %w", ErrBackupFailed, err)
	}

	header := NewBackupHeader()
	header.TotalPages = uint64(len(files))
	header.SetCompressed(opts.Compress)
	header.SetMultiFile(true)

	stats := &BackupStats{TotalPages: header.TotalPages}
	written, err := backupWriter{
		headerSize:     BackupHeaderSize,
		compress:       opts.Compress,
		checksumStored: true,
		body: func(w io.Writer) error {
			size, err := writeStorageFiles(w, files)
			stats.TotalBytes = size
			return err
		},
		header: func(checksum uint32, _ int64) ([]byte, error) {
			header.Checksum = checksum
			return header.Serialize()
		},
	}.write(opts.OutputPath)
	if err != nil {
		return nil, fmt.Errorf("%w: %w", ErrBackupFailed, err)
	}

	stats.CompressedBytes = written.compressedSize
	stats.Duration = time.Since(startTime)
	return stats, nil
}

// existingStorageFiles returns the paths of the storage files in dataDir.
func existingStorageFiles(dataDir string) ([]string, error) {
	var paths []string
	for _, name := range StorageFiles {
		path := filepath.Join(dataDir, name)
		_, err := os.Stat(path)
		if errors.Is(err, os.ErrNotExist) {
			continue
		}
		if err != nil {
			return nil, err
		}
		paths = append(paths, path)
	}
	return paths, nil
}

// writeStorageFiles writes the number of files and then each file, and returns
// the total size of the files.
func writeStorageFiles(w io.Writer, paths []string) (int64, error) {
	count := uint32(len(paths)) // #nosec G115 -- at most len(StorageFiles) paths
	if err := binary.Write(w, binary.LittleEndian, count); err != nil {
		return 0, err
	}
	var total int64
	for _, path := range paths {
		size, err := writeStorageFile(w, path)
		if err != nil {
			return total, fmt.Errorf("back up %s: %w", path, err)
		}
		total += size
	}
	return total, nil
}

// writeStorageFile writes the name, the size and the content of a file.
func writeStorageFile(w io.Writer, path string) (size int64, err error) {
	f, err := os.Open(path) // #nosec G304 -- fixed file name in the operator's data directory
	if err != nil {
		return 0, err
	}
	defer fsutil.CloseInto(&err, f)

	info, err := f.Stat()
	if err != nil {
		return 0, err
	}
	size = info.Size()
	name := []byte(filepath.Base(path))
	nameLen := uint16(len(name)) // #nosec G115 -- a name from StorageFiles
	for _, field := range []any{nameLen, name, size} {
		if err := binary.Write(w, binary.LittleEndian, field); err != nil {
			return 0, err
		}
	}
	// Copy exactly size bytes. A server that still runs can append to the file
	// during the copy, and more bytes than size would break the layout.
	if _, err := io.CopyN(w, f, size); err != nil {
		return 0, err
	}
	return size, nil
}
