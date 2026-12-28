package logging

import (
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"os"
	"sort"
	"strconv"
	"sync"
	"sync/atomic"
	"time"

	"github.com/KilimcininKorOglu/oba/internal/storage"
	"github.com/KilimcininKorOglu/oba/internal/storage/engine"
)

const (
	// logsDN is the parent of every log entry.
	logsDN = "ou=logs"

	// maxPendingEntries limits the startup buffer of the cluster mode.
	maxPendingEntries = 1000
)

// errStoreClosed is returned for operations on a closed log store.
var errStoreClosed = errors.New("log store is closed")

// LogEntry represents a single log entry stored in the database.
type LogEntry struct {
	ID        uint64         `json:"id"`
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
	mu            sync.RWMutex
	db            *engine.ObaDB
	clusterWriter ClusterWriter
	archive       *LogArchive
	nextID        uint64
	maxEntries    int
	stored        int // entries in the database of a standalone server

	// Buffer for entries written before cluster writer is set
	pendingEntries []*storage.Entry
	clusterMode    bool // Flag to indicate cluster mode is enabled

	// Retry buffer for entries the leader did not accept yet.
	// retryMu is never held together with mu.
	retryBuffer  []*storage.Entry
	retryMu      sync.Mutex
	retryRunning bool

	idMu   sync.Mutex // guards idTerm; taken before mu
	idTerm uint64     // the term as the leader for which nextID is current

	dropMu   sync.Mutex    // held while entries move to the archive; taken before mu
	dropped  atomic.Uint64 // the ID of the last dropped entry of a cluster node
	newest   atomic.Uint64 // the ID of the last stored entry of a cluster node
	trimming atomic.Bool   // a background job removes old entries
}

// ClusterWriter interface for cluster-aware write operations.
type ClusterWriter interface {
	PutLog(entry *storage.Entry) error
	// DeleteLogs deletes the entries up to an ID on all nodes, DropLogs only on
	// this node.
	DeleteLogs(upTo uint64) error
	DropLogs(upTo uint64) error
	IsLeader() bool
	LeaderAddr() string
	NodeID() uint64
	Term() uint64

	// LeaderReady tells if this node leads and has applied all earlier entries.
	LeaderReady() bool

	// ForwardLog sends an entry to the leader. It returns false without an error
	// when a later try can succeed.
	ForwardLog(data []byte) (bool, error)
}

// LogStoreConfig holds configuration for the log store.
type LogStoreConfig struct {
	Enabled    bool
	DBPath     string
	MaxEntries int
	MaxAge     time.Duration // Max age before archiving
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
		SyncOnWrite:       false,
	})
	if err != nil {
		return nil, fmt.Errorf("failed to open log database: %w", err)
	}

	store := &LogStore{
		db:         db,
		maxEntries: maxEntries,
		nextID:     1,
	}

	// Create archive manager if archive directory is configured
	if cfg.ArchiveDir != "" {
		store.archive, err = NewLogArchive(ArchiveConfig{
			Enabled:    true,
			ArchiveDir: cfg.ArchiveDir,
			MaxAge:     cfg.MaxAge,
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

// loadNextID continues after the highest ID that was ever stored. It never lowers
// nextID. It also counts the entries.
func (s *LogStore) loadNextID() error {
	maxID, err := Dropped(s.db)
	if err != nil {
		return err
	}
	s.dropped.Store(maxID)
	s.stored = 0
	err = s.forEachEntry(func(_ string, entry LogEntry) {
		maxID = max(maxID, entry.ID)
		s.stored++
	})
	s.nextID = max(s.nextID, maxID+1)
	return err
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
	// Raft's own logs go to stdout only. Storing them would never end:
	// Raft log -> Write -> Propose -> Raft log. This check stays before the
	// lock, because Raft may log while another Write holds it.
	if source == "raft" {
		return nil
	}

	entry := LogEntry{
		Timestamp: time.Now().UTC(),
		Level:     level,
		Message:   msg,
		Source:    source,
		User:      user,
		RequestID: requestID,
		Fields:    fields,
	}

	cw, stored, err := s.accept(entry)
	if cw == nil {
		return err
	}
	// The lock is free here: the calls below wait for the network.
	return s.writeCluster(cw, stored)
}

// accept prepares an entry for the cluster writer. Its ID comes later from the
// leader. Without a cluster writer accept stores or buffers the entry and returns
// a nil writer.
func (s *LogStore) accept(entry LogEntry) (ClusterWriter, *storage.Entry, error) {
	s.mu.Lock()
	defer s.mu.Unlock()

	if s.db == nil {
		return nil, nil, nil
	}

	if s.clusterWriter != nil {
		entry.Fields = withNodeID(entry.Fields, s.clusterWriter.NodeID())
		return s.clusterWriter, logEntryToEntry(entry), nil
	}

	// Cluster mode is enabled but cluster writer is not ready yet.
	// Buffer startup logs so they can be flushed via Raft after writer is set.
	if s.clusterMode {
		if len(s.pendingEntries) < maxPendingEntries {
			s.pendingEntries = append(s.pendingEntries, logEntryToEntry(entry))
		}
		return nil, nil, nil
	}

	entry.ID = s.nextID
	s.nextID++
	return nil, nil, s.writeLocal(logEntryToEntry(entry))
}

// withNodeID returns fields with nodeId set. A nodeId that is already present
// stays, because a forwarded entry names the node it comes from.
func withNodeID(fields map[string]any, nodeID uint64) map[string]any {
	if _, exists := fields["nodeId"]; exists {
		return fields
	}
	result := map[string]any{"nodeId": nodeID}
	maps.Copy(result, fields)
	return result
}

// writeLocal writes an entry directly to local database (no Raft).
// The caller holds s.mu.
func (s *LogStore) writeLocal(entry *storage.Entry) error {
	err := storage.Update(s.db, func(tx any) error {
		if _, err := s.db.Get(tx, logsDN); err != nil {
			if err := s.db.Put(tx, newLogsParent()); err != nil {
				return err
			}
		}
		return s.db.Put(tx, entry)
	})
	if err != nil {
		return err
	}
	s.stored++
	if uint64(s.stored) < s.trimAt() { // #nosec G115 -- a count is not negative
		return nil
	}
	return s.trimOldEntries()
}

// trimOldEntries archives and removes the oldest entries above maxEntries.
// It is for the standalone mode; EntryStored does it in a cluster.
// The caller holds s.mu.
func (s *LogStore) trimOldEntries() error {
	type storedEntry struct {
		dn    string
		entry LogEntry
	}
	var stored []storedEntry
	err := s.forEachEntry(func(dn string, entry LogEntry) {
		stored = append(stored, storedEntry{dn: dn, entry: entry})
	})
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

	entries := make([]LogEntry, 0, deleteCount)
	dns := make([]string, 0, deleteCount)
	for _, old := range stored[:deleteCount] {
		entries = append(entries, old.entry)
		dns = append(dns, old.dn)
	}

	// Without a written archive the entries stay in the database.
	if s.archive != nil {
		if _, err := s.archive.Archive(entries); err != nil {
			return fmt.Errorf("archive old log entries: %w", err)
		}
	}
	return s.deleteLocal(dns)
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

// writer returns the cluster writer, or nil in standalone mode.
func (s *LogStore) writer() ClusterWriter {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return s.clusterWriter
}

// Clear removes all log entries.
func (s *LogStore) Clear() error {
	if cw := s.writer(); cw != nil {
		return s.takeAll(cw, func([]LogEntry) error { return nil })
	}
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
	if cw := s.writer(); cw != nil {
		var file *ArchiveFile
		err := s.takeAll(cw, func(entries []LogEntry) error {
			var err error
			file, err = s.archive.Archive(entries)
			return err
		})
		return file, err
	}

	s.mu.Lock()
	defer s.mu.Unlock()

	if s.db == nil {
		return nil, nil
	}

	var entries []LogEntry
	var dns []string
	err := s.forEachEntry(func(dn string, entry LogEntry) {
		entries = append(entries, entry)
		dns = append(dns, dn)
	})
	if err != nil || len(entries) == 0 {
		return nil, err
	}

	archiveFile, err := s.archive.Archive(entries)
	if err != nil {
		return nil, err
	}
	return archiveFile, s.deleteLocal(dns)
}

// Close closes the log store and releases resources.
func (s *LogStore) Close() error {
	s.dropMu.Lock() // A running archive job ends first.
	defer s.dropMu.Unlock()
	s.mu.Lock()
	defer s.mu.Unlock()

	if s.db != nil {
		err := s.db.Close()
		s.db = nil
		return err
	}
	return nil
}

// Engine returns the underlying storage engine for cluster replication.
func (s *LogStore) Engine() storage.StorageEngine {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return s.db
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

// reportError reports a failure of a background job. The job has no caller to
// return the error to, and the log store cannot log its own failure.
func reportError(action string, err error) {
	if _, werr := fmt.Fprintf(os.Stderr, "log store: %s: %v\n", action, err); werr != nil {
		return // stderr itself is broken; no channel is left
	}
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
	stored := storage.NewEntry("id=" + id + "," + logsDN)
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
