package logging

import (
	"encoding/json"
	"errors"
	"fmt"
	"time"

	"github.com/KilimcininKorOglu/oba/internal/storage"
)

const (
	// maxRetryEntries limits the retry buffer; the oldest entries go first.
	maxRetryEntries = 10000

	// retryInterval is the pause between two deliveries of the retry buffer.
	retryInterval = 2 * time.Second

	// forwardAttempts is how often Write tries the leader before it buffers.
	forwardAttempts = 3
)

// errLeaderNotReady reports a delivery that can succeed later.
var errLeaderNotReady = errors.New("leader not ready")

// SetClusterWriter sets the cluster writer for cluster-aware write operations.
// It also flushes any pending entries that were buffered before the cluster writer was set.
func (s *LogStore) SetClusterWriter(cw ClusterWriter) {
	s.mu.Lock()
	pending := s.pendingEntries
	s.pendingEntries = nil
	s.clusterWriter = cw
	s.mu.Unlock()

	// Flush pending entries through cluster writer (async to wait for Raft to be ready)
	if len(pending) > 0 && cw != nil {
		go s.flushPendingEntries(cw, pending)
	}
}

// flushPendingEntries writes buffered entries to the cluster after Raft is ready.
func (s *LogStore) flushPendingEntries(cw ClusterWriter, pending []*storage.Entry) {
	// Wait for Raft to stabilize (leader election)
	time.Sleep(5 * time.Second)

	// Only leader can write to Raft, followers skip flushing
	// Their logs will not be persisted (this is acceptable for system startup logs)
	if !cw.IsLeader() {
		return
	}

	for _, entry := range pending {
		if err := s.writeViaRaft(cw, entry); err != nil {
			reportError("flush startup entry "+entry.DN, err)
		}
	}
}

// EnableClusterMode enables cluster mode buffering for log entries.
// Call this before cluster writer is set to buffer early log entries.
func (s *LogStore) EnableClusterMode() {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.clusterMode = true
	s.pendingEntries = make([]*storage.Entry, 0, 100)
}

// PendingCount returns the number of pending entries (for debugging).
func (s *LogStore) PendingCount() int {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return len(s.pendingEntries)
}

// writeCluster delivers an entry to the leader, or buffers it for the retry
// worker while no leader accepts it.
func (s *LogStore) writeCluster(cw ClusterWriter, entry *storage.Entry) error {
	for attempt := 1; ; attempt++ {
		err := s.deliver(cw, entry)
		if !errors.Is(err, errLeaderNotReady) {
			return err
		}
		if attempt == forwardAttempts || cw.LeaderAddr() == "" {
			s.addToRetryBuffer(entry)
			return nil
		}
		time.Sleep(time.Duration(attempt) * 100 * time.Millisecond)
	}
}

// deliver writes the entry through Raft on the leader and forwards it to the
// leader on every other node.
func (s *LogStore) deliver(cw ClusterWriter, entry *storage.Entry) error {
	if cw.IsLeader() {
		err := s.writeViaRaft(cw, entry)
		if err != nil && !cw.IsLeader() {
			// The node lost the leadership during the write.
			return errors.Join(errLeaderNotReady, err)
		}
		return err
	}
	return forward(cw, entry)
}

// ReceiveForwarded stores an entry that another node sent to this leader.
func (s *LogStore) ReceiveForwarded(data []byte) error {
	var entry LogEntry
	if err := json.Unmarshal(data, &entry); err != nil {
		return fmt.Errorf("forwarded log entry: %w", err)
	}
	s.mu.RLock()
	cw := s.clusterWriter
	s.mu.RUnlock()
	if cw == nil {
		return errLeaderNotReady
	}
	return s.writeViaRaft(cw, logEntryToEntry(entry))
}

// newClusterID returns the next free ID of the cluster. Only the leader gives
// IDs, because the state machine skips an entry whose ID exists. A new leader
// first looks for the last ID that the earlier leaders gave.
func (s *LogStore) newClusterID(cw ClusterWriter) (uint64, error) {
	s.idMu.Lock()
	defer s.idMu.Unlock()

	term := cw.Term()
	if term != s.idTerm && !cw.LeaderReady() {
		return 0, errLeaderNotReady
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.db == nil {
		return 0, errStoreClosed
	}
	if term != s.idTerm {
		if err := s.loadNextID(); err != nil {
			return 0, err
		}
		s.idTerm = term
	}
	id := s.nextID
	s.nextID++
	return id, nil
}

// withClusterID returns the entry with an ID that is free in the cluster.
func (s *LogStore) withClusterID(cw ClusterWriter, entry *storage.Entry) (*storage.Entry, error) {
	logEntry, err := entryToLogEntry(entry)
	if err != nil {
		return nil, err
	}
	if logEntry.ID, err = s.newClusterID(cw); err != nil {
		return nil, err
	}
	return logEntryToEntry(logEntry), nil
}

// writeViaRaft writes an entry through Raft consensus (leader only).
func (s *LogStore) writeViaRaft(cw ClusterWriter, entry *storage.Entry) error {
	entry, err := s.withClusterID(cw, entry)
	if err != nil {
		return err
	}
	exists, err := s.parentExists()
	if err != nil {
		return err
	}
	if !exists {
		if err := cw.PutLog(newLogsParent()); err != nil {
			return err
		}
	}
	return cw.PutLog(entry)
}

// parentExists reports whether the parent of the log entries is stored locally.
func (s *LogStore) parentExists() (bool, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()

	if s.db == nil {
		return false, errStoreClosed
	}

	exists := false
	err := storage.View(s.db, func(tx any) error {
		_, err := s.db.Get(tx, logsDN)
		exists = err == nil
		return nil
	})
	return exists, err
}

// forward sends an entry to the leader once.
func forward(cw ClusterWriter, entry *storage.Entry) error {
	logEntry, err := entryToLogEntry(entry)
	if err != nil {
		return err
	}
	data, err := json.Marshal(logEntry)
	if err != nil {
		return err
	}
	stored, err := cw.ForwardLog(data)
	if err != nil {
		return err
	}
	if !stored {
		return errLeaderNotReady
	}
	return nil
}

// addToRetryBuffer adds an entry to the retry buffer and starts the retry worker if needed.
func (s *LogStore) addToRetryBuffer(entry *storage.Entry) {
	s.retryMu.Lock()
	defer s.retryMu.Unlock()

	s.retryBuffer = append(s.retryBuffer, entry)
	s.limitRetryBuffer()

	if !s.retryRunning {
		s.retryRunning = true
		go s.retryWorker()
	}
}

// limitRetryBuffer drops the oldest entries above the limit.
// The caller holds s.retryMu.
func (s *LogStore) limitRetryBuffer() {
	if excess := len(s.retryBuffer) - maxRetryEntries; excess > 0 {
		s.retryBuffer = s.retryBuffer[excess:]
	}
}

// retryWorker delivers the retry buffer until it is empty or the store closes.
func (s *LogStore) retryWorker() {
	ticker := time.NewTicker(retryInterval)
	defer ticker.Stop()

	for range ticker.C {
		if s.processRetryBuffer() {
			return
		}
	}
}

// processRetryBuffer tries to deliver every buffered entry once. It returns
// true when nothing is left and the worker must end.
func (s *LogStore) processRetryBuffer() bool {
	s.mu.RLock()
	cw := s.clusterWriter
	closed := s.db == nil
	s.mu.RUnlock()

	entries := s.takeRetries(closed || cw == nil)
	if len(entries) == 0 {
		return true
	}

	var failed []*storage.Entry
	for _, entry := range entries {
		if err := s.deliver(cw, entry); err != nil {
			failed = append(failed, entry)
		}
	}

	s.retryMu.Lock()
	defer s.retryMu.Unlock()
	s.retryBuffer = append(failed, s.retryBuffer...)
	s.limitRetryBuffer()
	return false
}

// takeRetries empties the retry buffer and returns its entries. With an empty
// buffer, or with discard set, it returns nil and marks the worker as ended.
func (s *LogStore) takeRetries(discard bool) []*storage.Entry {
	s.retryMu.Lock()
	defer s.retryMu.Unlock()

	entries := s.retryBuffer
	s.retryBuffer = nil
	if discard || len(entries) == 0 {
		s.retryRunning = false
		return nil
	}
	return entries
}
