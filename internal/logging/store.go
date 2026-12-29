package logging

import (
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"sort"
	"strconv"
	"sync"
	"time"

	"github.com/KilimcininKorOglu/oba/internal/storage"
	"github.com/KilimcininKorOglu/oba/internal/storage/engine"
)

const (
	// logsDN is the parent of every log entry.
	logsDN = "ou=logs"

	// minTrimBatch is how many entries above the limit a server collects before
	// it moves them, so that an archive file does not hold a single line.
	minTrimBatch = 100
)

// LogEntry represents a single log entry stored in the database.
type LogEntry struct {
	ID        uint64         `json:"id"`             // Unique on its server
	Node      uint64         `json:"node,omitempty"` // Set by a Collector, not stored
	Timestamp time.Time      `json:"timestamp"`
	Level     string         `json:"level"`
	Message   string         `json:"message"`
	Source    string         `json:"source,omitempty"`
	User      string         `json:"user,omitempty"`
	RequestID string         `json:"request_id,omitempty"`
	Fields    map[string]any `json:"fields,omitempty"`
}

// LogStore provides persistent storage for log entries using ObaDB.
type LogStore struct {
	mu         sync.RWMutex
	db         *engine.ObaDB
	archive    *LogArchive
	nextID     uint64
	maxEntries int
	maxAge     time.Duration
	stored     int // entries in the database
}

// LogStoreConfig holds configuration for the log store.
type LogStoreConfig struct {
	Enabled    bool
	DBPath     string
	MaxEntries int
	MaxAge     time.Duration // Max age before archiving (0 = no limit)
	ArchiveDir string        // Directory for archives (empty = no archiving)
	Compress   bool          // Compress archives
	RetainDays int           // Days to retain archives (0 = forever)
}

// NewLogStore creates a new log store with the given configuration.
func NewLogStore(cfg LogStoreConfig) (*LogStore, error) {
	if !cfg.Enabled {
		return nil, nil
	}

	maxEntries := cfg.MaxEntries
	if maxEntries <= 0 {
		maxEntries = 100000
	}

	db, err := engine.Open(cfg.DBPath, storage.EngineOptions{
		PageSize:          4096,
		BufferPoolSize:    64,
		InitialPages:      16,
		CreateIfNotExists: true,
	})
	if err != nil {
		return nil, fmt.Errorf("failed to open log database: %w", err)
	}

	store := &LogStore{
		db:         db,
		maxEntries: maxEntries,
		maxAge:     cfg.MaxAge,
		nextID:     1,
	}

	// Create archive manager if archive directory is configured
	if cfg.ArchiveDir != "" {
		store.archive, err = NewLogArchive(ArchiveConfig{
			Enabled:    true,
			ArchiveDir: cfg.ArchiveDir,
			Compress:   cfg.Compress,
			RetainDays: cfg.RetainDays,
		})
		if err != nil {
			return nil, errors.Join(fmt.Errorf("failed to create archive: %w", err), db.Close())
		}
	}

	// Load next ID from existing entries
	if err := store.loadNextID(); err != nil {
		return nil, errors.Join(err, db.Close())
	}

	return store, nil
}

// loadNextID continues after the highest stored ID and counts the entries.
func (s *LogStore) loadNextID() error {
	return s.forEachEntry(func(_ string, entry LogEntry) {
		s.nextID = max(s.nextID, entry.ID+1)
		s.stored++
	})
}

// forEachEntry calls fn for every stored log entry. The caller holds s.mu and
// has checked that the store is open.
func (s *LogStore) forEachEntry(fn func(dn string, entry LogEntry)) error {
	return storage.View(s.db, func(tx any) error {
		iter := s.db.SearchByDN(tx, logsDN, storage.ScopeOneLevel)
		defer iter.Close()

		for iter.Next() {
			entry := iter.Entry()
			if entry.DN == logsDN {
				continue
			}
			logEntry, err := entryToLogEntry(entry)
			if err != nil {
				return err
			}
			fn(entry.DN, logEntry)
		}
		return iter.Error()
	})
}

// Write adds a new log entry to the store.
func (s *LogStore) Write(level, msg, source, user, requestID string, fields map[string]any) error {
	s.mu.Lock()
	defer s.mu.Unlock()

	if s.db == nil {
		return nil
	}
	entry := LogEntry{
		ID:        s.nextID,
		Timestamp: time.Now().UTC(),
		Level:     level,
		Message:   msg,
		Source:    source,
		User:      user,
		RequestID: requestID,
		Fields:    fields,
	}

	s.nextID++
	err := storage.Update(s.db, func(tx any) error {
		_, err := s.db.Get(tx, logsDN)
		if errors.Is(err, engine.ErrEntryNotFound) {
			err = s.db.Put(tx, newLogsParent())
		}
		if err != nil {
			return err
		}
		return s.db.Put(tx, logEntryToEntry(entry))
	})
	if err != nil {
		return err
	}
	s.stored++
	if s.stored < s.trimAt() {
		return nil
	}
	return s.trimOldEntries()
}

// trimAt returns the number of entries at which those above the limit go to the
// archive: the limit and one batch.
func (s *LogStore) trimAt() int {
	return s.maxEntries + max(s.maxEntries/10, min(s.maxEntries, minTrimBatch))
}

// trimOldEntries archives and removes the oldest entries above maxEntries.
// The caller holds s.mu.
func (s *LogStore) trimOldEntries() error {
	stored, err := s.storedEntries()
	if err != nil {
		return err
	}
	deleteCount := len(stored) - s.maxEntries
	if deleteCount <= 0 {
		return nil
	}

	// Sort by ID (oldest first)
	sort.Slice(stored, func(i, j int) bool {
		return stored[i].entry.ID < stored[j].entry.ID
	})
	_, err = s.moveToArchive(stored[:deleteCount])
	return err
}

// ApplyRetention moves the entries that are older than the maximum age to the
// archive, and deletes the archives beyond the retention period.
func (s *LogStore) ApplyRetention(now time.Time) error {
	err := s.moveAgedEntries(now)
	if s.archive != nil {
		_, cleanupErr := s.archive.cleanup(now)
		err = errors.Join(err, cleanupErr)
	}
	return err
}

func (s *LogStore) moveAgedEntries(now time.Time) error {
	s.mu.Lock()
	defer s.mu.Unlock()

	if s.db == nil || s.maxAge <= 0 {
		return nil
	}
	stored, err := s.storedEntries()
	if err != nil {
		return err
	}
	oldest := now.Add(-s.maxAge)
	aged := slices.DeleteFunc(stored, func(e storedEntry) bool { return !e.entry.Timestamp.Before(oldest) })
	_, err = s.moveToArchive(aged)
	return err
}

// storedEntry is a log entry with its place in the database.
type storedEntry struct {
	dn    string
	entry LogEntry
}

// storedEntries returns all entries of the database. The caller holds s.mu.
func (s *LogStore) storedEntries() ([]storedEntry, error) {
	var stored []storedEntry
	err := s.forEachEntry(func(dn string, entry LogEntry) {
		stored = append(stored, storedEntry{dn: dn, entry: entry})
	})
	return stored, err
}

// moveToArchive writes the entries to one archive file and then deletes them
// from the database. Without an archive it only deletes them. The caller holds
// s.mu.
func (s *LogStore) moveToArchive(old []storedEntry) (*ArchiveFile, error) {
	if len(old) == 0 {
		return nil, nil
	}
	entries := make([]LogEntry, len(old))
	dns := make([]string, len(old))
	for i, e := range old {
		entries[i], dns[i] = e.entry, e.dn
	}

	// Without a written archive the entries stay in the database.
	var file *ArchiveFile
	if s.archive != nil {
		var err error
		if file, err = s.archive.Archive(entries); err != nil {
			return nil, fmt.Errorf("archive old log entries: %w", err)
		}
	}
	return file, s.deleteLocal(dns)
}

// deleteLocal deletes the entries in one transaction. The caller holds s.mu.
func (s *LogStore) deleteLocal(dns []string) error {
	err := storage.Update(s.db, func(tx any) error {
		for _, dn := range dns {
			if err := s.db.Delete(tx, dn); err != nil {
				return fmt.Errorf("delete %s: %w", dn, err)
			}
		}
		return nil
	})
	if err == nil {
		s.stored -= len(dns)
	}
	return err
}

// Clear removes all log entries.
func (s *LogStore) Clear() error {
	s.mu.Lock()
	defer s.mu.Unlock()

	if s.db == nil {
		return nil
	}

	var dns []string
	err := s.forEachEntry(func(dn string, _ LogEntry) { dns = append(dns, dn) })
	if err != nil {
		return err
	}
	if err := s.deleteLocal(dns); err != nil {
		return err
	}
	s.nextID = 1
	return nil
}

// ArchiveNow forces immediate archiving of all entries.
func (s *LogStore) ArchiveNow() (*ArchiveFile, error) {
	if s.archive == nil {
		return nil, fmt.Errorf("archiving not enabled")
	}
	s.mu.Lock()
	defer s.mu.Unlock()

	if s.db == nil {
		return nil, nil
	}

	stored, err := s.storedEntries()
	if err != nil {
		return nil, err
	}
	return s.moveToArchive(stored)
}

// Close closes the log store and releases resources.
func (s *LogStore) Close() error {
	s.mu.Lock()
	defer s.mu.Unlock()

	if s.db != nil {
		err := s.db.Close()
		s.db = nil
		return err
	}
	return nil
}

// ListArchives returns all archive files.
func (s *LogStore) ListArchives() ([]ArchiveFile, error) {
	if s.archive == nil {
		return nil, nil
	}
	return s.archive.ListArchives()
}

// GetArchiveStats returns statistics about archives, or nil without archiving.
func (s *LogStore) GetArchiveStats() (*ArchiveStats, error) {
	if s.archive == nil {
		return nil, nil
	}
	return s.archive.GetArchiveStats()
}

// CleanupOldArchives removes archives older than retention period.
func (s *LogStore) CleanupOldArchives() (int, error) {
	if s.archive == nil {
		return 0, nil
	}
	return s.archive.CleanupOldArchives()
}

// newLogsParent builds the parent entry of all log entries.
func newLogsParent() *storage.Entry {
	parent := storage.NewEntry(logsDN)
	parent.SetStringAttribute("objectclass", "organizationalUnit")
	parent.SetStringAttribute("ou", "logs")
	return parent
}

// logEntryToEntry converts a log entry to its storage form.
func logEntryToEntry(entry LogEntry) *storage.Entry {
	id := strconv.FormatUint(entry.ID, 10)
	stored := storage.NewEntry("cn=" + id + "," + logsDN)
	stored.SetStringAttribute("objectclass", "logEntry")
	stored.SetStringAttribute("logid", id)
	stored.SetStringAttribute("timestamp", entry.Timestamp.Format(time.RFC3339Nano))
	stored.SetStringAttribute("level", entry.Level)
	stored.SetStringAttribute("message", entry.Message)

	for name, value := range map[string]string{
		"source":    entry.Source,
		"user":      entry.User,
		"requestid": entry.RequestID,
	} {
		if value != "" {
			stored.SetStringAttribute(name, value)
		}
	}

	if len(entry.Fields) > 0 {
		stored.SetStringAttribute("fields", encodeFields(entry.Fields))
	}
	return stored
}

// encodeFields encodes the fields as JSON. A field that JSON cannot hold, such
// as a channel, is stored in its text form so that the entry is not lost.
func encodeFields(fields map[string]any) string {
	data, err := json.Marshal(fields)
	if err == nil {
		return string(data)
	}
	text := make(map[string]string, len(fields))
	for name, value := range fields {
		text[name] = fmt.Sprint(value)
	}
	data, err = json.Marshal(text)
	if err != nil {
		return strconv.Quote(err.Error())
	}
	return string(data)
}

// entryToLogEntry converts a storage entry to a LogEntry.
func entryToLogEntry(entry *storage.Entry) (LogEntry, error) {
	first := func(name string) string {
		if values := entry.GetAttribute(name); len(values) > 0 {
			return string(values[0])
		}
		return ""
	}

	logEntry := LogEntry{
		Level:     first("level"),
		Message:   first("message"),
		Source:    first("source"),
		User:      first("user"),
		RequestID: first("requestid"),
	}

	var err error
	if id := first("logid"); id != "" {
		if logEntry.ID, err = strconv.ParseUint(id, 10, 64); err != nil {
			return LogEntry{}, fmt.Errorf("log entry %s: %w", entry.DN, err)
		}
	}
	if ts := first("timestamp"); ts != "" {
		if logEntry.Timestamp, err = time.Parse(time.RFC3339Nano, ts); err != nil {
			return LogEntry{}, fmt.Errorf("log entry %s: %w", entry.DN, err)
		}
	}
	if fields := entry.GetAttribute("fields"); len(fields) > 0 {
		if err := json.Unmarshal(fields[0], &logEntry.Fields); err != nil {
			// Older versions stored an empty text for fields JSON cannot hold.
			logEntry.Fields = map[string]any{"unreadableFields": string(fields[0])}
		}
	}
	return logEntry, nil
}
