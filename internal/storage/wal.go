// Package storage provides the core storage engine components for ObaDB.
package storage

import (
	"bufio"
	"encoding/binary"
	"errors"
	"fmt"
	"iter"
	"os"
	"sync"

	"github.com/KilimcininKorOglu/oba/internal/crypto"
	"github.com/KilimcininKorOglu/oba/internal/fsutil"
)

// WAL constants.
const (
	// WALBufferSize is the default size of the WAL write buffer.
	WALBufferSize = 64 * 1024 // 64KB

	// WALMaxRecordSize is the maximum allowed WAL record size (safety limit).
	WALMaxRecordSize = 256 * 1024 * 1024 // 256MB

	// WALRecordLengthSize is the size of the length prefix for each record.
	WALRecordLengthSize = 4
)

// WAL errors.
var (
	ErrWALClosed       = errors.New("WAL is closed")
	ErrWALCorrupted    = errors.New("WAL file is corrupted")
	ErrWALTruncateLSN  = errors.New("cannot truncate to LSN greater than current")
	ErrWALInvalidLSN   = errors.New("invalid LSN")
	ErrWALReadPastEnd  = errors.New("read past end of WAL")
	ErrWALRecordLength = errors.New("invalid WAL record length")
	ErrWALReadOnly     = errors.New("WAL is read-only")
	ErrWALFailed       = errors.New("WAL is unusable after a failed write")
)

// errWALIncomplete reports a record that ends after the end of the file.
var errWALIncomplete = fmt.Errorf("%w: incomplete record", ErrWALCorrupted)

// WAL represents the Write-Ahead Log for durability and crash recovery.
// All modifications are logged to the WAL before being applied to data pages,
// ensuring atomicity and durability.
type WAL struct {
	file       *os.File
	path       string
	currentLSN uint64
	mu         sync.Mutex
	closed     bool
	readOnly   bool

	// size is the length of the valid records in the file. The records in
	// buffer follow them.
	size   int64
	buffer []byte

	// unsynced is true when a record was written after the last sync.
	unsynced bool

	// marked is true when the last record is a WALSynced record.
	marked bool

	// failed is set when the file no longer has a known content.
	failed error

	// Index for fast LSN lookup: maps LSN to file offset
	lsnIndex map[uint64]int64

	// Encryption key (nil if encryption is disabled)
	encryptionKey *crypto.EncryptionKey
}

// OpenWAL opens or creates a WAL file at the given path.
func OpenWAL(path string) (*WAL, error) {
	return OpenWALWithEncryption(path, nil)
}

// OpenWALWithEncryption opens or creates a WAL file with optional encryption.
func OpenWALWithEncryption(path string, encryptionKey *crypto.EncryptionKey) (*WAL, error) {
	file, err := fsutil.OpenFile(path, os.O_RDWR|os.O_CREATE)
	if err != nil {
		return nil, err
	}
	return newWAL(file, path, encryptionKey, false)
}

// OpenWALReadOnly opens an existing WAL file for reading. It never changes the
// file.
func OpenWALReadOnly(path string, encryptionKey *crypto.EncryptionKey) (*WAL, error) {
	file, err := os.Open(path) // #nosec G304 -- fixed file name in the operator's data directory
	if err != nil {
		return nil, err
	}
	return newWAL(file, path, encryptionKey, true)
}

func newWAL(file *os.File, path string, encryptionKey *crypto.EncryptionKey, readOnly bool) (*WAL, error) {
	wal := &WAL{
		file:          file,
		path:          path,
		readOnly:      readOnly,
		encryptionKey: encryptionKey,
	}
	if err := wal.recover(); err != nil {
		return nil, errors.Join(err, file.Close())
	}
	return wal, nil
}

// recover reads the records of the file and rebuilds the LSN index. It drops an
// incomplete last record, which a crash during a write leaves behind.
func (w *WAL) recover() error {
	info, err := w.file.Stat()
	if err != nil {
		return err
	}
	fileSize := info.Size()

	w.size = 0
	w.buffer = nil
	w.lsnIndex = make(map[uint64]int64)
	w.currentLSN = max(w.currentLSN, 1)

	for w.size < fileSize {
		record, next, err := w.readRecord(w.size, fileSize)
		if err != nil {
			return w.dropTornTail(fileSize, err)
		}
		w.lsnIndex[record.LSN] = w.size
		w.currentLSN = max(w.currentLSN, record.LSN+1)
		w.size = next
	}
	return nil
}

// dropTornTail removes the unreadable end of the file, which starts at w.size.
// It keeps the file and returns an error when that end is no torn write: a
// wrong encryption key or damage in the middle must not erase the log.
func (w *WAL) dropTornTail(fileSize int64, cause error) error {
	if !errors.Is(cause, ErrWALCorrupted) {
		return cause
	}
	torn, err := w.isTornTail(fileSize, cause)
	if err != nil {
		return err
	}
	if !torn {
		return fmt.Errorf("%s: record at offset %d: %w", w.path, w.size, cause)
	}
	if w.readOnly {
		return nil
	}
	if err := w.file.Truncate(w.size); err != nil {
		return err
	}
	return w.file.Sync()
}

// isTornTail reports whether the bytes from w.size to the end of the file are
// records that no sync completed. A crash can damage any of them, because the
// disk does not write them in order. A synced commit or a WALSynced record after
// the damage proves that the damaged record was on the disk before.
func (w *WAL) isTornTail(fileSize int64, cause error) (bool, error) {
	if w.size == 0 {
		return errors.Is(cause, errWALIncomplete), nil
	}
	tail := make([]byte, fileSize-w.size)
	if _, err := w.file.ReadAt(tail, w.size); err != nil {
		return false, err
	}
	if len(tail) >= WALRecordLengthSize {
		end := WALRecordLengthSize + int64(binary.LittleEndian.Uint32(tail))
		if end == int64(len(tail)) {
			return true, nil // The last record of the file
		}
	}
	for i := 1; i < len(tail); i++ {
		record, _, err := w.parseRecord(tail[i:])
		if err == nil && record.followsSync() {
			return false, nil
		}
	}
	return true, nil
}

// followsSync tells if all records before this one were on the disk when it was
// written.
func (r *WALRecord) followsSync() bool {
	return r.Type == WALSynced || r.Type == WALCommit && len(r.NewData) > 0
}

// readRecord reads the record at offset and returns the offset after it. The
// records of the file end at limit.
func (w *WAL) readRecord(offset, limit int64) (*WALRecord, int64, error) {
	var prefix [WALRecordLengthSize]byte
	if limit-offset < WALRecordLengthSize {
		return nil, 0, errWALIncomplete
	}
	if _, err := w.file.ReadAt(prefix[:], offset); err != nil {
		return nil, 0, err
	}
	length := int64(binary.LittleEndian.Uint32(prefix[:]))
	if err := checkRecordLength(length, limit-offset-WALRecordLengthSize); err != nil {
		return nil, 0, err
	}
	body := make([]byte, length)
	if _, err := w.file.ReadAt(body, offset+WALRecordLengthSize); err != nil {
		return nil, 0, err
	}
	record, err := w.decodeRecord(body)
	if err != nil {
		return nil, 0, err
	}
	return record, offset + WALRecordLengthSize + length, nil
}

// parseRecord reads the record at the start of buf and returns its size with
// the length prefix.
func (w *WAL) parseRecord(buf []byte) (*WALRecord, int64, error) {
	if len(buf) < WALRecordLengthSize {
		return nil, 0, errWALIncomplete
	}
	length := int64(binary.LittleEndian.Uint32(buf))
	if err := checkRecordLength(length, int64(len(buf)-WALRecordLengthSize)); err != nil {
		return nil, 0, err
	}
	end := WALRecordLengthSize + length
	record, err := w.decodeRecord(buf[WALRecordLengthSize:end])
	return record, end, err
}

func checkRecordLength(length, available int64) error {
	if length < WALRecordHeaderSize || length > WALMaxRecordSize {
		return fmt.Errorf("%w: %w", ErrWALCorrupted, ErrWALRecordLength)
	}
	if length > available {
		return errWALIncomplete
	}
	return nil
}

// decodeRecord decrypts and checks the body of a record.
func (w *WAL) decodeRecord(body []byte) (*WALRecord, error) {
	if w.encryptionKey != nil {
		plain, err := w.encryptionKey.Decrypt(body)
		if err != nil {
			return nil, fmt.Errorf("%w: wrong encryption key or damaged record: %w", ErrWALCorrupted, err)
		}
		body = plain
	}
	record := &WALRecord{}
	if err := record.DeserializeAndValidate(body); err != nil {
		return nil, fmt.Errorf("%w: %w", ErrWALCorrupted, err)
	}
	return record, nil
}

// encodeRecord returns the record as it stands in the file, with its length
// prefix.
func (w *WAL) encodeRecord(record *WALRecord) ([]byte, error) {
	body, err := record.Serialize()
	if err != nil {
		return nil, err
	}
	if w.encryptionKey != nil {
		if body, err = w.encryptionKey.Encrypt(body); err != nil {
			return nil, err
		}
	}
	if len(body) > WALMaxRecordSize {
		return nil, ErrWALDataTooLarge
	}
	frame := make([]byte, WALRecordLengthSize, WALRecordLengthSize+len(body))
	binary.LittleEndian.PutUint32(frame, uint32(len(body))) // #nosec G115 -- at most WALMaxRecordSize
	return append(frame, body...), nil
}

// writable returns the reason why the log takes no more records.
func (w *WAL) writable() error {
	switch {
	case w.closed:
		return ErrWALClosed
	case w.readOnly:
		return ErrWALReadOnly
	default:
		return w.failed
	}
}

// Append writes a WAL record and returns its LSN.
// The record's LSN field will be set to the assigned LSN.
// The record is durable after the next Sync.
func (w *WAL) Append(record *WALRecord) (uint64, error) {
	w.mu.Lock()
	defer w.mu.Unlock()

	if err := w.writable(); err != nil {
		return 0, err
	}
	return w.append(record)
}

func (w *WAL) append(record *WALRecord) (uint64, error) {
	record.LSN = w.currentLSN
	frame, err := w.encodeRecord(record)
	if err != nil {
		return 0, err
	}
	if len(w.buffer)+len(frame) > WALBufferSize {
		if err := w.flushBuffer(); err != nil {
			return 0, err
		}
	}
	w.lsnIndex[record.LSN] = w.size + int64(len(w.buffer))
	w.buffer = append(w.buffer, frame...)
	w.currentLSN++
	w.unsynced, w.marked = true, false
	return record.LSN, nil
}

// AppendWritten writes a record and returns when it is in the file, where every
// other reader finds it. It is durable after the next Sync. When it returns an
// error, the log does not hold the record.
func (w *WAL) AppendWritten(record *WALRecord) (uint64, error) {
	w.mu.Lock()
	defer w.mu.Unlock()

	if err := w.writable(); err != nil {
		return 0, err
	}
	if err := w.flushBuffer(); err != nil {
		return 0, err
	}
	start := w.size
	lsn, err := w.append(record)
	if err != nil {
		return 0, err
	}
	if err := w.flushBuffer(); err != nil {
		return 0, w.dropRecord(lsn, start, err)
	}
	return lsn, nil
}

// AppendSync writes a record and returns when it is on disk. When it returns an
// error, the log does not hold the record.
func (w *WAL) AppendSync(record *WALRecord) (uint64, error) {
	w.mu.Lock()
	defer w.mu.Unlock()

	if err := w.writable(); err != nil {
		return 0, err
	}
	// The record tells a reader that all records before it are complete.
	if err := w.syncEarlier(); err != nil {
		return 0, err
	}

	start := w.size
	lsn, err := w.append(record)
	if err != nil {
		return 0, err
	}
	if err := w.flushAndSync(); err != nil {
		return 0, w.dropRecord(lsn, start, err)
	}
	return lsn, nil
}

// dropRecord takes back the last record, which starts at offset. When that
// fails too, the log takes no more records, because the record can still reach
// the disk.
func (w *WAL) dropRecord(lsn uint64, offset int64, cause error) error {
	delete(w.lsnIndex, lsn)
	w.buffer = w.buffer[:0]
	w.size = offset
	err := w.file.Truncate(offset)
	if err == nil {
		err = w.file.Sync()
	}
	if err != nil {
		w.failed = fmt.Errorf("%w: %w", ErrWALFailed, errors.Join(cause, err))
		return w.failed
	}
	return cause
}

// flushBuffer writes the buffer contents to the file. A failed write is
// repeated at the same offset by the next flush.
func (w *WAL) flushBuffer() error {
	if len(w.buffer) == 0 {
		return nil
	}
	if _, err := w.file.WriteAt(w.buffer, w.size); err != nil {
		return err
	}
	w.size += int64(len(w.buffer))
	w.buffer = w.buffer[:0]
	return nil
}

func (w *WAL) flushAndSync() error {
	if err := w.flushBuffer(); err != nil {
		return err
	}
	if err := w.file.Sync(); err != nil {
		return err
	}
	w.unsynced = false
	return nil
}

// syncEarlier syncs the records that Append wrote. After a failed sync the log
// takes no more records: the system can drop the data and report the next sync
// as a success.
func (w *WAL) syncEarlier() error {
	if !w.unsynced {
		return nil
	}
	if err := w.flushBuffer(); err != nil {
		return err
	}
	if err := w.flushAndSync(); err != nil {
		w.failed = fmt.Errorf("%w: %w", ErrWALFailed, err)
		return w.failed
	}
	return nil
}

// Sync ensures all WAL records are durably written to disk.
func (w *WAL) Sync() error {
	w.mu.Lock()
	defer w.mu.Unlock()

	if err := w.writable(); err != nil {
		return err
	}
	return w.syncEarlier()
}

// SyncMarked is Sync for lazy commits that somebody relies on from now on. It
// marks in the log that they are complete, so that later damage to them is not
// taken for an interrupted write.
func (w *WAL) SyncMarked() error {
	w.mu.Lock()
	defer w.mu.Unlock()

	if err := w.writable(); err != nil {
		return err
	}
	if w.marked || !w.unsynced {
		return nil
	}
	if err := w.syncEarlier(); err != nil {
		return err
	}
	// The mark needs no sync. Without it, a reader treats damage before it as an
	// interrupted write.
	if _, err := w.append(NewWALRecord(0, 0, WALSynced)); err != nil {
		return err
	}
	w.marked = true
	return w.flushBuffer()
}

// Rewrite atomically replaces the content of the log with the given records.
// The LSNs continue after the last one of the old content. When it fails, the
// log keeps the old content.
func (w *WAL) Rewrite(records iter.Seq[*WALRecord]) error {
	w.mu.Lock()
	defer w.mu.Unlock()

	if err := w.writable(); err != nil {
		return err
	}
	return w.replace(func(next *walImage) error {
		for record := range records {
			record.LSN = next.currentLSN
			if err := next.add(w, record); err != nil {
				return err
			}
		}
		return nil
	})
}

// Truncate removes all WAL records with LSN less than or equal to the given LSN.
// This is typically called after a checkpoint to reclaim space.
func (w *WAL) Truncate(lsn uint64) error {
	w.mu.Lock()
	defer w.mu.Unlock()

	if err := w.writable(); err != nil {
		return err
	}
	return w.replace(func(next *walImage) error {
		for offset := int64(0); offset < w.size; {
			record, end, err := w.readRecord(offset, w.size)
			if err != nil {
				return err
			}
			if record.LSN > lsn {
				if err := next.add(w, record); err != nil {
					return err
				}
			}
			offset = end
		}
		return nil
	})
}

// walImage is the new content of a log while it is written.
type walImage struct {
	out        *bufio.Writer
	size       int64
	currentLSN uint64
	lsnIndex   map[uint64]int64
}

func (n *walImage) add(w *WAL, record *WALRecord) error {
	frame, err := w.encodeRecord(record)
	if err != nil {
		return err
	}
	if _, err := n.out.Write(frame); err != nil {
		return err
	}
	n.lsnIndex[record.LSN] = n.size
	n.size += int64(len(frame))
	n.currentLSN = max(n.currentLSN, record.LSN+1)
	return nil
}

// replace writes a new content to a temporary file and puts it in place of the
// log file.
func (w *WAL) replace(fill func(next *walImage) error) error {
	if err := w.flushBuffer(); err != nil {
		return err
	}
	staged, err := fsutil.Stage(w.path)
	if err != nil {
		return err
	}
	next := &walImage{
		out:        bufio.NewWriterSize(staged, WALBufferSize),
		currentLSN: w.currentLSN,
		lsnIndex:   make(map[uint64]int64),
	}
	err = fill(next)
	if err == nil {
		err = next.out.Flush()
	}
	if err != nil {
		return errors.Join(err, staged.Discard())
	}
	return w.swap(staged, next)
}

// swap puts the staged file in place. The log file is closed during the
// rename, because Windows does not replace an open file.
func (w *WAL) swap(staged *fsutil.Staged, next *walImage) error {
	closeErr := w.file.Close()
	commitErr := fsutil.Commit(staged)

	file, err := fsutil.OpenFile(w.path, os.O_RDWR)
	if err != nil {
		w.failed = fmt.Errorf("%w: %w", ErrWALFailed, errors.Join(closeErr, commitErr, err))
		return w.failed
	}
	w.file = file

	if err := errors.Join(closeErr, commitErr); err != nil {
		// The path can hold the old or the new content now.
		if readErr := w.recover(); readErr != nil {
			w.failed = fmt.Errorf("%w: %w", ErrWALFailed, errors.Join(err, readErr))
			return w.failed
		}
		return err
	}
	w.size = next.size
	w.lsnIndex = next.lsnIndex
	w.currentLSN = next.currentLSN
	w.unsynced, w.marked = false, false
	return nil
}

// Iterator returns a WAL iterator starting from the given LSN. When the
// buffered records cannot be flushed, the iterator is empty and its Error
// returns the reason.
func (w *WAL) Iterator(startLSN uint64) *WALIterator {
	w.mu.Lock()
	defer w.mu.Unlock()

	return &WALIterator{
		err:        w.flushBuffer(), // Makes all records readable
		wal:        w,
		currentLSN: startLSN,
		offset:     -1, // Will be set on first Next() call
	}
}

// CurrentLSN returns the next LSN that will be assigned.
func (w *WAL) CurrentLSN() uint64 {
	w.mu.Lock()
	defer w.mu.Unlock()
	return w.currentLSN
}

// Close closes the WAL file.
func (w *WAL) Close() error {
	w.mu.Lock()
	defer w.mu.Unlock()

	if w.closed {
		return nil
	}
	w.closed = true

	if w.readOnly || w.failed != nil {
		return w.file.Close()
	}
	return errors.Join(w.flushAndSync(), w.file.Close())
}

// WALIterator iterates over WAL records in order.
type WALIterator struct {
	wal        *WAL
	currentLSN uint64
	offset     int64
	err        error
}

// Next advances to the next record and returns true if successful.
func (it *WALIterator) Next() bool {
	if it.err != nil {
		return false
	}

	it.wal.mu.Lock()
	defer it.wal.mu.Unlock()

	// Find the offset for current LSN
	offset, exists := it.wal.lsnIndex[it.currentLSN]
	if !exists {
		lsn, found := it.wal.nextLSN(it.currentLSN)
		if !found {
			return false
		}
		it.currentLSN = lsn
		offset = it.wal.lsnIndex[lsn]
	}

	it.offset = offset
	return true
}

// nextLSN returns the lowest LSN in the log that is not below lsn.
func (w *WAL) nextLSN(lsn uint64) (uint64, bool) {
	var next uint64
	found := false
	for candidate := range w.lsnIndex {
		if candidate >= lsn && (!found || candidate < next) {
			next = candidate
			found = true
		}
	}
	return next, found
}

// Record returns the current WAL record.
func (it *WALIterator) Record() (*WALRecord, error) {
	if it.offset < 0 {
		return nil, ErrWALInvalidLSN
	}

	it.wal.mu.Lock()
	defer it.wal.mu.Unlock()

	record, _, err := it.wal.readRecord(it.offset, it.wal.size)
	if err != nil {
		return nil, err
	}

	// Advance to next LSN for subsequent Next() call
	it.currentLSN = record.LSN + 1

	return record, nil
}

// Error returns any error encountered during iteration.
func (it *WALIterator) Error() error {
	return it.err
}

// LSN returns the current LSN being iterated.
func (it *WALIterator) LSN() uint64 {
	return it.currentLSN
}
