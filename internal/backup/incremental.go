// Package backup provides backup and restore functionality for ObaDB.
package backup

import (
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"maps"
	"math"
	"os"
	"path/filepath"
	"slices"
	"time"

	"github.com/KilimcininKorOglu/oba/internal/fsutil"
	"github.com/KilimcininKorOglu/oba/internal/storage"
)

// Incremental backup constants.
const (
	// IncrementalMagicByte0-3 form the magic number for incremental backups.
	IncrementalMagicByte0 = 'O'
	IncrementalMagicByte1 = 'B'
	IncrementalMagicByte2 = 'A'
	IncrementalMagicByte3 = 'I'

	// IncrementalHeaderSize is the size of the incremental backup header in bytes.
	IncrementalHeaderSize = 80

	// MetadataFileName is the name of the backup metadata file.
	MetadataFileName = "backup_metadata.oba"

	// pageIDSize is the size of the page ID before each page of an incremental
	// backup.
	pageIDSize = 8
)

// IncrementalMagic is the magic number for incremental backup files.
var IncrementalMagic = [4]byte{IncrementalMagicByte0, IncrementalMagicByte1, IncrementalMagicByte2, IncrementalMagicByte3}

// Incremental backup errors.
var (
	ErrNoBaseBackup            = errors.New("no base backup found, run full backup first")
	ErrInvalidIncrementalMagic = errors.New("invalid incremental backup magic number")
	ErrWALNotAvailable         = errors.New("WAL is not available")
	ErrMetadataNotFound        = errors.New("backup metadata not found")
	ErrInvalidMetadata         = errors.New("invalid backup metadata")
)

// IncrementalHeader represents the header of an incremental backup file. The
// file holds its fields in this order, little-endian and without padding.
// Layout (80 bytes):
//   - Bytes 0-3:   Magic number ("OBAI")
//   - Bytes 4-7:   Version (uint32)
//   - Bytes 8-15:  Timestamp (int64, Unix timestamp)
//   - Bytes 16-19: Flags (uint32)
//   - Bytes 20-23: PageSize (uint32)
//   - Bytes 24-31: BaseLSN (uint64) - LSN of the base backup
//   - Bytes 32-39: CurrentLSN (uint64) - Current LSN at backup time
//   - Bytes 40-47: PageCount (uint64) - Number of modified pages
//   - Bytes 48-55: TotalBytes (uint64) - Total size of page data
//   - Bytes 56-59: Checksum (uint32, CRC32 of all page data)
//   - Bytes 60-79: Reserved
type IncrementalHeader struct {
	Magic      [4]byte
	Version    uint32
	Timestamp  int64
	Flags      uint32
	PageSize   uint32
	BaseLSN    uint64
	CurrentLSN uint64
	PageCount  uint64
	TotalBytes uint64
	Checksum   uint32
	Reserved   [20]byte
}

// NewIncrementalHeader creates a new incremental backup header with default values.
func NewIncrementalHeader() *IncrementalHeader {
	return &IncrementalHeader{
		Magic:     IncrementalMagic,
		Version:   BackupVersion,
		Timestamp: time.Now().Unix(),
		Flags:     0,
	}
}

// IsCompressed returns true if the backup is compressed.
func (h *IncrementalHeader) IsCompressed() bool {
	return h.Flags&BackupFlagCompressed != 0
}

// SetCompressed sets the compressed flag.
func (h *IncrementalHeader) SetCompressed(compressed bool) {
	if compressed {
		h.Flags |= BackupFlagCompressed
	} else {
		h.Flags &^= BackupFlagCompressed
	}
}

// Serialize writes the incremental header to a byte slice.
func (h *IncrementalHeader) Serialize() ([]byte, error) {
	buf := make([]byte, IncrementalHeaderSize)
	return buf, h.SerializeTo(buf)
}

// SerializeTo writes the incremental header to an existing byte slice.
func (h *IncrementalHeader) SerializeTo(buf []byte) error {
	if len(buf) < IncrementalHeaderSize {
		return ErrInvalidBackup
	}
	_, err := binary.Encode(buf, binary.LittleEndian, h)
	return err
}

// Deserialize reads the incremental header from a byte slice.
func (h *IncrementalHeader) Deserialize(buf []byte) error {
	if len(buf) < IncrementalHeaderSize {
		return ErrInvalidBackup
	}
	_, err := binary.Decode(buf, binary.LittleEndian, h)
	return err
}

// Validate validates the incremental header.
func (h *IncrementalHeader) Validate() error {
	if h.Magic != IncrementalMagic {
		return ErrInvalidIncrementalMagic
	}

	if h.Version == 0 || h.Version > BackupVersion {
		return ErrUnsupportedFormat
	}

	return nil
}

// BackupMetadata stores information about the last backup for incremental backups.
type BackupMetadata struct {
	LastBackupLSN  uint64
	LastBackupTime int64
	BackupType     string // "full" or "incremental"
	BackupPath     string
}

// IncrementalBackupManager extends BackupManager with incremental backup support.
type IncrementalBackupManager struct {
	*BackupManager
	wal         *storage.WAL
	metadataDir string
}

// NewIncrementalBackupManager creates a new IncrementalBackupManager.
func NewIncrementalBackupManager(pageManager *storage.PageManager, wal *storage.WAL, metadataDir string) *IncrementalBackupManager {
	return &IncrementalBackupManager{
		BackupManager: NewBackupManager(pageManager),
		wal:           wal,
		metadataDir:   metadataDir,
	}
}

// IncrementalBackup performs an incremental backup that only captures changes since the last backup.
func (ibm *IncrementalBackupManager) IncrementalBackup(opts *BackupOptions) (*BackupStats, error) {
	if err := opts.Validate(); err != nil {
		return nil, err
	}

	if ibm.pageManager == nil {
		return nil, ErrNilPageManager
	}

	if ibm.wal == nil {
		return nil, ErrWALNotAvailable
	}

	startTime := time.Now()
	stats := &BackupStats{}

	// Read last backup LSN from metadata
	lastLSN, err := ibm.readLastBackupLSN()
	if err != nil {
		return nil, fmt.Errorf("%w: %w", ErrNoBaseBackup, err)
	}

	currentLSN := ibm.wal.CurrentLSN()
	if currentLSN <= lastLSN {
		// No changes since last backup
		stats.Duration = time.Since(startTime)
		return stats, nil
	}

	pages, err := ibm.pagesModifiedSince(lastLSN)
	if err != nil {
		return nil, fmt.Errorf("%w: read WAL: %w", ErrBackupFailed, err)
	}

	header := NewIncrementalHeader()
	header.BaseLSN = lastLSN
	header.CurrentLSN = currentLSN
	header.SetCompressed(opts.Compress)

	written, err := ibm.writeIncremental(opts.OutputPath, header, pages)
	if err != nil {
		return nil, fmt.Errorf("%w: %w", ErrBackupFailed, err)
	}

	// The next incremental backup starts at this LSN, so it is recorded only
	// after the backup file is in place.
	if err := ibm.writeLastBackupLSN(currentLSN, "incremental", opts.OutputPath); err != nil {
		return nil, fmt.Errorf("%w: failed to update metadata: %w", ErrBackupFailed, err)
	}

	stats.TotalPages = header.PageCount
	stats.TotalBytes = written.fileSize
	stats.CompressedBytes = written.compressedSize
	stats.Duration = time.Since(startTime)
	return stats, nil
}

// pagesModifiedSince returns the sorted IDs of the pages that WAL records from
// lsn on changed. Page 0 is the file header, which no backup holds.
func (ibm *IncrementalBackupManager) pagesModifiedSince(lsn uint64) ([]storage.PageID, error) {
	modified := make(map[storage.PageID]struct{})
	iter := ibm.wal.Iterator(lsn)
	for iter.Next() {
		record, err := iter.Record()
		if err != nil {
			return nil, err
		}
		if record.Type == storage.WALUpdate && record.PageID != 0 {
			modified[record.PageID] = struct{}{}
		}
	}
	if err := iter.Error(); err != nil {
		return nil, err
	}
	return slices.Sorted(maps.Keys(modified)), nil
}

// writeIncremental writes the pages to the backup file at path and completes
// header. Each page follows its page ID.
func (ibm *IncrementalBackupManager) writeIncremental(path string, header *IncrementalHeader, pages []storage.PageID) (writtenBackup, error) {
	header.PageSize = storage.PageSize
	header.PageCount = uint64(len(pages))
	return backupWriter{
		headerSize: IncrementalHeaderSize,
		compress:   header.IsCompressed(),
		body: func(w io.Writer) error {
			for _, id := range pages {
				if err := binary.Write(w, binary.LittleEndian, id); err != nil {
					return fmt.Errorf("write page ID %d: %w", id, err)
				}
				if err := writePage(w, ibm.pageManager, id); err != nil {
					return err
				}
			}
			return nil
		},
		header: func(checksum uint32, written int64) ([]byte, error) {
			header.Checksum = checksum
			header.TotalBytes = uint64(written) // #nosec G115 -- a count of written bytes
			return header.Serialize()
		},
	}.write(path)
}

// IncrementalRestore restores from an incremental backup file.
func (ibm *IncrementalBackupManager) IncrementalRestore(opts *RestoreOptions) (stats *BackupStats, err error) {
	if err := opts.Validate(); err != nil {
		return nil, err
	}

	if ibm.pageManager == nil {
		return nil, ErrNilPageManager
	}

	startTime := time.Now()
	in, err := os.Open(opts.InputPath)
	if err != nil {
		return nil, fmt.Errorf("%w: %w", ErrRestoreFailed, err)
	}
	defer fsutil.CloseInto(&err, in)

	stats = &BackupStats{}
	err = readIncrementalPages(in, opts.Verify, func(id storage.PageID, data []byte) error {
		if err := restorePage(ibm.pageManager, data, &id); err != nil {
			return err
		}
		stats.TotalPages++
		return nil
	})
	if err != nil {
		return nil, fmt.Errorf("%w: %w", ErrRestoreFailed, err)
	}
	if err := ibm.pageManager.Sync(); err != nil {
		return nil, fmt.Errorf("%w: %w", ErrRestoreFailed, err)
	}

	stats.Duration = time.Since(startTime)
	return stats, nil
}

// readIncrementalPages calls fn with each page of an incremental backup file.
// The page data is valid only during the call.
func readIncrementalPages(in io.ReadSeeker, verify bool, fn func(id storage.PageID, data []byte) error) error {
	header := &IncrementalHeader{}
	if err := readHeader(in, IncrementalHeaderSize, header); err != nil {
		return err
	}
	if err := checkPageSize(header.PageSize); err != nil {
		return err
	}
	reader, err := header.data().open(in, verify)
	if err != nil {
		return err
	}
	return readRecords(reader, pageIDSize+storage.PageSize, func(record []byte) error {
		id := storage.PageID(binary.LittleEndian.Uint64(record[:pageIDSize]))
		return fn(id, record[pageIDSize:])
	})
}

// readMetadataFile returns the content of the backup metadata file.
func (ibm *IncrementalBackupManager) readMetadataFile() ([]byte, error) {
	data, err := os.ReadFile(filepath.Join(ibm.metadataDir, MetadataFileName)) // #nosec G304 -- fixed file name in the operator's metadata directory
	if errors.Is(err, os.ErrNotExist) {
		return nil, ErrMetadataNotFound
	}
	return data, err
}

// readLastBackupLSN reads the last backup LSN from metadata file.
func (ibm *IncrementalBackupManager) readLastBackupLSN() (uint64, error) {
	data, err := ibm.readMetadataFile()
	if err != nil {
		return 0, err
	}

	if len(data) < 8 {
		return 0, ErrInvalidMetadata
	}

	return binary.LittleEndian.Uint64(data[:8]), nil
}

// writeLastBackupLSN writes the last backup LSN to metadata file.
// Layout: LSN (8 bytes) + Timestamp (8 bytes) + Type length (2 bytes) + Type +
// Path length (2 bytes) + Path
func (ibm *IncrementalBackupManager) writeLastBackupLSN(lsn uint64, backupType, backupPath string) error {
	// Ensure metadata directory exists
	if err := fsutil.MkdirAll(ibm.metadataDir); err != nil {
		return err
	}

	data := binary.LittleEndian.AppendUint64(nil, lsn)
	data, err := binary.Append(data, binary.LittleEndian, time.Now().Unix())
	if err != nil {
		return err
	}
	for _, text := range []string{backupType, backupPath} {
		if len(text) > math.MaxUint16 {
			return fmt.Errorf("%w: text of %d bytes is too long", ErrInvalidMetadata, len(text))
		}
		data = binary.LittleEndian.AppendUint16(data, uint16(len(text))) // #nosec G115 -- checked above
		data = append(data, text...)
	}

	return fsutil.WriteFile(filepath.Join(ibm.metadataDir, MetadataFileName), data)
}

// GetLastBackupInfo returns information about the last backup.
func (ibm *IncrementalBackupManager) GetLastBackupInfo() (*BackupMetadata, error) {
	data, err := ibm.readMetadataFile()
	if err != nil {
		return nil, err
	}

	metadata := &BackupMetadata{}
	n, err := binary.Decode(data, binary.LittleEndian, &metadata.LastBackupLSN)
	if err != nil {
		return nil, ErrInvalidMetadata
	}
	data = data[n:]
	n, err = binary.Decode(data, binary.LittleEndian, &metadata.LastBackupTime)
	if err != nil {
		return nil, ErrInvalidMetadata
	}

	backupType, data, ok := cutText(data[n:])
	if !ok {
		return nil, ErrInvalidMetadata
	}
	metadata.BackupType = backupType

	// The path is only informative, so a file without it is still usable.
	if path, _, ok := cutText(data); ok {
		metadata.BackupPath = path
	}
	return metadata, nil
}

// cutText splits data after a text with a 2-byte length prefix. ok is false
// when the text is cut off.
func cutText(data []byte) (text string, rest []byte, ok bool) {
	if len(data) < 2 {
		return "", nil, false
	}
	end := 2 + int(binary.LittleEndian.Uint16(data))
	if end > len(data) {
		return "", nil, false
	}
	return string(data[2:end]), data[end:], true
}

// RecordFullBackup records a full backup in the metadata for incremental backup chain.
func (ibm *IncrementalBackupManager) RecordFullBackup(lsn uint64, backupPath string) error {
	return ibm.writeLastBackupLSN(lsn, "full", backupPath)
}

// VerifyIncrementalBackup verifies the integrity of an incremental backup file.
func (ibm *IncrementalBackupManager) VerifyIncrementalBackup(path string) (err error) {
	in, err := os.Open(path) // #nosec G304 -- path is a command-line argument of the operator
	if err != nil {
		return fmt.Errorf("%w: %w", ErrInvalidBackup, err)
	}
	defer fsutil.CloseInto(&err, in)

	header := &IncrementalHeader{}
	if err := readHeader(in, IncrementalHeaderSize, header); err != nil {
		return fmt.Errorf("%w: %w", ErrInvalidBackup, err)
	}
	return header.data().verify(in)
}

// GetIncrementalBackupInfo returns information about an incremental backup file.
func (ibm *IncrementalBackupManager) GetIncrementalBackupInfo(path string) (header *IncrementalHeader, err error) {
	in, err := os.Open(path) // #nosec G304 -- path is a command-line argument of the operator
	if err != nil {
		return nil, fmt.Errorf("%w: %w", ErrInvalidBackup, err)
	}
	defer fsutil.CloseInto(&err, in)

	header = &IncrementalHeader{}
	if err := readHeader(in, IncrementalHeaderSize, header); err != nil {
		return nil, fmt.Errorf("%w: %w", ErrInvalidBackup, err)
	}
	return header, nil
}
