package raft

import (
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"slices"
	"sync"

	"github.com/KilimcininKorOglu/oba/internal/fsutil"
)

// Log entry types.
const (
	LogEntryCommand uint8 = iota // LDAP operation command
	LogEntryConfig               // Cluster configuration change
	LogEntryNoop                 // No-op entry for leader election
)

const (
	// logEntryHeaderSize is [Index:8][Term:8][Type:1][CommandLen:4].
	logEntryHeaderSize = 21

	// lengthPrefixSize is the size of the length before a record in the log
	// file and before an entry in an AppendEntries message.
	lengthPrefixSize = 4

	// maxLogEntrySize limits a serialized entry. One entry must fit into one
	// message, or the leader could never replicate it.
	maxLogEntrySize = maxMessageSize - 1024
)

// LogEntry represents a single entry in the Raft log.
type LogEntry struct {
	Index   uint64 // Log index (1-based)
	Term    uint64 // Term when entry was created
	Type    uint8  // Entry type (LogEntryCommand, LogEntryConfig, LogEntryNoop)
	Command []byte // Serialized command data
}

// size returns the length of the serialized entry.
func (e *LogEntry) size() int {
	return logEntryHeaderSize + len(e.Command)
}

// Serialize encodes the log entry to bytes.
// Format: [Index:8][Term:8][Type:1][CommandLen:4][Command:N]
func (e *LogEntry) Serialize() []byte {
	buf := make([]byte, 0, e.size())
	buf = binary.LittleEndian.AppendUint64(buf, e.Index)
	buf = binary.LittleEndian.AppendUint64(buf, e.Term)
	buf = append(buf, e.Type)
	buf = binary.LittleEndian.AppendUint32(buf, uint32(len(e.Command))) // #nosec G115 -- RaftLog.Append refuses entries above maxLogEntrySize
	return append(buf, e.Command...)
}

// DeserializeLogEntry decodes a log entry from bytes.
func DeserializeLogEntry(data []byte) (*LogEntry, error) {
	d := decoder{data: data}
	entry := &LogEntry{
		Index: d.uint64(),
		Term:  d.uint64(),
		Type:  d.byte(),
	}
	entry.Command = d.take(int(d.uint32()))
	if err := d.err(); err != nil {
		return nil, err
	}
	return entry, nil
}

// RaftLog manages the Raft log entries with disk persistence.
//
// The log file is a journal of [length:4][entry] records. A record with index i
// replaces entry i and drops every entry after it, so a truncation needs no
// record of its own: it is always followed by an append.
type RaftLog struct {
	mu       sync.RWMutex
	entries  []*LogEntry
	file     *os.File // Log file handle, nil without persistence
	fileSize int64    // Length of the valid records in file
	torn     bool     // file can hold a partial record after fileSize
}

// NewRaftLog creates a new Raft log with an initial noop entry at index 0.
func NewRaftLog() *RaftLog {
	return &RaftLog{
		entries: []*LogEntry{
			{Index: 0, Term: 0, Type: LogEntryNoop},
		},
	}
}

// NewRaftLogWithDir creates a new Raft log with disk persistence.
func NewRaftLogWithDir(dataDir string) (*RaftLog, error) {
	l := NewRaftLog()
	if dataDir == "" {
		return l, nil
	}

	if err := fsutil.MkdirAll(dataDir); err != nil {
		return nil, err
	}
	f, err := fsutil.OpenFile(filepath.Join(dataDir, "raft.log"), os.O_RDWR|os.O_CREATE)
	if err != nil {
		return nil, err
	}
	l.file = f

	if err := l.loadFromDisk(); err != nil {
		return nil, errors.Join(fmt.Errorf("load raft log: %w", err), f.Close())
	}
	return l, nil
}

// loadFromDisk loads log entries from the log file. A crash during an append
// leaves a partial record at the end. No other node has an acknowledgement for
// it, so the next append overwrites it.
func (l *RaftLog) loadFromDisk() error {
	for {
		record, err := l.readRecord(l.fileSize)
		if errors.Is(err, io.EOF) {
			return nil
		}
		if errors.Is(err, io.ErrUnexpectedEOF) {
			l.torn = true
			return nil
		}
		if err != nil {
			return fmt.Errorf("record at offset %d: %w", l.fileSize, err)
		}
		if err := l.replay(record); err != nil {
			return fmt.Errorf("record at offset %d: %w", l.fileSize, err)
		}
		l.fileSize += int64(lengthPrefixSize + len(record))
	}
}

// readRecord reads the record at offset. It returns io.EOF at the end of the
// file and io.ErrUnexpectedEOF for a partial record.
func (l *RaftLog) readRecord(offset int64) ([]byte, error) {
	reader := io.NewSectionReader(l.file, offset, lengthPrefixSize+maxMessageSize)

	prefix := make([]byte, lengthPrefixSize)
	if _, err := io.ReadFull(reader, prefix); err != nil {
		return nil, err
	}
	length := binary.LittleEndian.Uint32(prefix)
	if length == 0 {
		// File systems fill the blocks of an unfinished write with zeros.
		return nil, io.ErrUnexpectedEOF
	}
	if length > maxMessageSize {
		return nil, ErrLogCorrupted
	}

	record := make([]byte, length)
	if _, err := io.ReadFull(reader, record); err != nil {
		return nil, io.ErrUnexpectedEOF
	}
	return record, nil
}

// replay applies one record of the log file to the entries in memory.
func (l *RaftLog) replay(record []byte) error {
	entry, err := DeserializeLogEntry(record)
	if err != nil {
		return err
	}
	if entry.Index == 0 {
		return nil
	}
	if entry.Index > uint64(len(l.entries)) {
		return fmt.Errorf("%w: entry %d follows entry %d", ErrLogCorrupted, entry.Index, len(l.entries)-1)
	}
	l.entries = append(l.entries[:entry.Index], entry)
	return nil
}

// persist writes an entry to the log file and syncs it. The caller holds l.mu.
func (l *RaftLog) persist(entry *LogEntry) error {
	if l.file == nil {
		return nil
	}

	// Remove a partial record first: a shorter one would leave its tail behind.
	if l.torn {
		if err := l.file.Truncate(l.fileSize); err != nil {
			return err
		}
	}
	l.torn = true

	data := entry.Serialize()
	record := binary.LittleEndian.AppendUint32(nil, uint32(len(data))) // #nosec G115 -- Append refuses entries above maxLogEntrySize
	record = append(record, data...)
	if _, err := l.file.WriteAt(record, l.fileSize); err != nil {
		return err
	}
	if err := l.file.Sync(); err != nil {
		return err
	}

	l.fileSize += int64(len(record))
	l.torn = false
	return nil
}

// Close closes the log file.
func (l *RaftLog) Close() error {
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.file != nil {
		return l.file.Close()
	}
	return nil
}

// Append persists a new entry to disk and then adds it to the log. On an error
// the log stays unchanged, and the node must not acknowledge the entry.
func (l *RaftLog) Append(entry *LogEntry) error {
	l.mu.Lock()
	defer l.mu.Unlock()

	if entry.size() > maxLogEntrySize {
		return fmt.Errorf("%w: raft log entry of %d bytes, limit %d", ErrFieldTooLarge, entry.size(), maxLogEntrySize)
	}
	if err := l.persist(entry); err != nil {
		return fmt.Errorf("persist raft log entry %d: %w", entry.Index, err)
	}
	l.entries = append(l.entries, entry)
	return nil
}

// Get returns the entry at the given index.
func (l *RaftLog) Get(index uint64) (*LogEntry, error) {
	l.mu.RLock()
	defer l.mu.RUnlock()
	if index >= uint64(len(l.entries)) {
		return nil, ErrLogIndexOutOfRange
	}
	return l.entries[index], nil
}

// LastIndex returns the index of the last entry.
func (l *RaftLog) LastIndex() uint64 {
	l.mu.RLock()
	defer l.mu.RUnlock()
	return uint64(max(len(l.entries), 1) - 1) // #nosec G115 -- never negative
}

// LastTerm returns the term of the last entry.
func (l *RaftLog) LastTerm() uint64 {
	l.mu.RLock()
	defer l.mu.RUnlock()
	if len(l.entries) == 0 {
		return 0
	}
	return l.entries[len(l.entries)-1].Term
}

// GetFrom returns all entries from the given index.
func (l *RaftLog) GetFrom(index uint64) []*LogEntry {
	l.mu.RLock()
	defer l.mu.RUnlock()
	if index >= uint64(len(l.entries)) {
		return nil
	}
	// Return a copy to avoid race conditions
	return slices.Clone(l.entries[index:])
}

// batchFrom returns the entries from index that fit into one AppendEntries
// message. It returns at least one entry when index is in the log.
func (l *RaftLog) batchFrom(index uint64) []*LogEntry {
	l.mu.RLock()
	defer l.mu.RUnlock()
	if index >= uint64(len(l.entries)) {
		return nil
	}

	entries := l.entries[index:]
	size, count := 0, 0
	for count < min(len(entries), maxBatchEntries) {
		size += lengthPrefixSize + entries[count].size()
		if count > 0 && size > maxBatchSize {
			break
		}
		count++
	}
	return slices.Clone(entries[:count])
}

// TruncateFrom removes all entries from the given index onwards.
func (l *RaftLog) TruncateFrom(index uint64) {
	l.mu.Lock()
	defer l.mu.Unlock()
	if index < uint64(len(l.entries)) {
		l.entries = l.entries[:index]
	}
}

// TruncateBefore removes all entries before the given index.
// Used after snapshot restore to discard entries included in the snapshot.
func (l *RaftLog) TruncateBefore(index uint64) {
	l.mu.Lock()
	defer l.mu.Unlock()
	if index > 0 && index <= uint64(len(l.entries)) {
		l.entries = l.entries[index:]
	} else if index > uint64(len(l.entries)) {
		// If index is beyond log, clear all entries
		l.entries = nil
	}
}

// Len returns the number of entries in the log.
func (l *RaftLog) Len() int {
	l.mu.RLock()
	defer l.mu.RUnlock()
	return len(l.entries)
}

// TermAt returns the term of the entry at the given index.
func (l *RaftLog) TermAt(index uint64) uint64 {
	l.mu.RLock()
	defer l.mu.RUnlock()
	if index >= uint64(len(l.entries)) {
		return 0
	}
	return l.entries[index].Term
}
