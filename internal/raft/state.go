package raft

import (
	"encoding/binary"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sync"
	"time"

	"github.com/KilimcininKorOglu/oba/internal/fsutil"
)

// Node states.
const (
	StateFollower uint8 = iota
	StateCandidate
	StateLeader
)

// StateString returns the string representation of a node state.
func StateString(state uint8) string {
	switch state {
	case StateFollower:
		return "follower"
	case StateCandidate:
		return "candidate"
	case StateLeader:
		return "leader"
	default:
		return "unknown"
	}
}

// Peer represents a remote node in the cluster.
type Peer struct {
	ID   uint64
	Addr string
}

// NodeConfig holds configuration for a Raft node.
type NodeConfig struct {
	ID               uint64        // Unique node ID
	Addr             string        // Raft RPC listen address
	Peers            []*Peer       // Cluster peers
	ElectionTimeout  time.Duration // Election timeout base
	HeartbeatTimeout time.Duration // Heartbeat interval
	DataDir          string        // Directory for persistent state
}

// DefaultNodeConfig returns default configuration.
func DefaultNodeConfig() *NodeConfig {
	return &NodeConfig{
		ElectionTimeout:  150 * time.Millisecond,
		HeartbeatTimeout: 50 * time.Millisecond,
	}
}

// Validate checks if the configuration is valid.
func (c *NodeConfig) Validate() error {
	if c.ID == 0 {
		return ErrInvalidConfig
	}
	if c.Addr == "" {
		return ErrInvalidConfig
	}
	if c.ElectionTimeout <= 0 {
		return ErrInvalidConfig
	}
	if c.HeartbeatTimeout <= 0 {
		return ErrInvalidConfig
	}
	if c.HeartbeatTimeout >= c.ElectionTimeout {
		return ErrInvalidConfig
	}
	return nil
}

// NodeState holds the state of a Raft node.
type NodeState struct {
	// Persistent state (must be saved to disk before responding to RPCs)
	currentTerm uint64
	votedFor    uint64 // 0 means not voted
	log         *RaftLog

	// Volatile state on all servers
	state       uint8
	commitIndex uint64
	lastApplied uint64

	// Volatile state on leaders (reinitialized after election)
	nextIndex  map[uint64]uint64 // peer ID -> next log index to send
	matchIndex map[uint64]uint64 // peer ID -> highest replicated index

	// Leader tracking
	leaderID uint64

	// Timing
	lastHeartbeat time.Time

	// Data directory for persistence
	dataDir string

	mu sync.RWMutex
}

// NewNodeState creates a new node state.
func NewNodeState() *NodeState {
	return &NodeState{
		currentTerm: 0,
		votedFor:    0,
		log:         NewRaftLog(),
		state:       StateFollower,
		commitIndex: 0,
		lastApplied: 0,
		nextIndex:   make(map[uint64]uint64),
		matchIndex:  make(map[uint64]uint64),
		leaderID:    0,
		dataDir:     "",
	}
}

// NewNodeStateWithDir creates a new node state with disk persistence.
func NewNodeStateWithDir(dataDir string) (*NodeState, error) {
	log, err := NewRaftLogWithDir(dataDir)
	if err != nil {
		return nil, err
	}

	s := &NodeState{
		currentTerm: 0,
		votedFor:    0,
		log:         log,
		state:       StateFollower,
		commitIndex: 0,
		lastApplied: 0,
		nextIndex:   make(map[uint64]uint64),
		matchIndex:  make(map[uint64]uint64),
		leaderID:    0,
		dataDir:     dataDir,
	}

	// Load persisted state
	if err := s.loadPersistedState(); err != nil {
		return nil, err
	}

	return s, nil
}

// loadPersistedState loads term and votedFor from disk.
// When persistent storage is present, we trust local DB state and resume from last log index.
func (s *NodeState) loadPersistedState() error {
	if s.dataDir == "" {
		return nil
	}

	// Load term and votedFor
	if err := s.loadTermAndVote(); err != nil {
		return err
	}

	s.commitIndex = s.log.LastIndex()

	// Load last applied index from disk if available.
	// If missing, resume from commitIndex to avoid expensive full replays.
	path := filepath.Join(s.dataDir, "last_applied.dat")
	lastAppliedData, err := os.ReadFile(path) // #nosec G304 -- fixed file name in the raft data directory
	if err == nil && len(lastAppliedData) >= 8 {
		s.lastApplied = binary.LittleEndian.Uint64(lastAppliedData)
		if s.lastApplied > s.commitIndex {
			s.lastApplied = s.commitIndex
		}
	} else {
		s.lastApplied = s.commitIndex
	}

	return nil
}

// loadTermAndVote reads the persisted term and vote. It fails on an unreadable
// or truncated file, because a node that forgot its vote could vote twice.
func (s *NodeState) loadTermAndVote() error {
	path := filepath.Join(s.dataDir, "term.dat")
	data, err := os.ReadFile(path) // #nosec G304 -- fixed file name in the raft data directory
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err != nil {
		return fmt.Errorf("read raft term: %w", err)
	}
	if len(data) < 16 {
		return fmt.Errorf("raft term file %s is truncated: %d bytes", path, len(data))
	}
	s.currentTerm = binary.LittleEndian.Uint64(data[0:8])
	s.votedFor = binary.LittleEndian.Uint64(data[8:16])
	return nil
}

// SetDataDir sets the data directory for persistence.
func (s *NodeState) SetDataDir(dir string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.dataDir = dir
}

// LoadLastApplied loads the last applied index from disk.
func (s *NodeState) LoadLastApplied() error {
	s.mu.Lock()
	defer s.mu.Unlock()

	if s.dataDir == "" {
		return nil
	}

	path := filepath.Join(s.dataDir, "last_applied.dat")
	data, err := os.ReadFile(path) // #nosec G304 -- fixed file name in the raft data directory
	if err != nil {
		if os.IsNotExist(err) {
			return nil
		}
		return err
	}

	if len(data) >= 8 {
		s.lastApplied = binary.LittleEndian.Uint64(data)
	}
	return nil
}

// CurrentTerm returns the current term.
func (s *NodeState) CurrentTerm() uint64 {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return s.currentTerm
}

// SetCurrentTerm persists the current term and then sets it. On an error the
// term stays unchanged.
func (s *NodeState) SetCurrentTerm(term uint64) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.storeTermAndVote(term, s.votedFor)
}

// VotedFor returns the candidate ID this node voted for in current term.
func (s *NodeState) VotedFor() uint64 {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return s.votedFor
}

// SetVotedFor records the vote for candidateID in term and reports whether the
// vote stands. It refuses when the node has moved to another term or already
// voted for another candidate. The vote is on disk before it is reported, so a
// restarted node cannot vote twice in one term.
func (s *NodeState) SetVotedFor(term, candidateID uint64) (bool, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.currentTerm != term || (s.votedFor != 0 && s.votedFor != candidateID) {
		return false, nil
	}
	if s.votedFor == candidateID {
		return true, nil
	}
	if err := s.storeTermAndVote(term, candidateID); err != nil {
		return false, err
	}
	return true, nil
}

// storeTermAndVote writes term and votedFor to disk and then sets them. On an
// error both stay unchanged. The caller holds s.mu.
func (s *NodeState) storeTermAndVote(term, votedFor uint64) error {
	if s.dataDir != "" {
		data := make([]byte, 16)
		binary.LittleEndian.PutUint64(data[0:8], term)
		binary.LittleEndian.PutUint64(data[8:16], votedFor)
		if err := fsutil.WriteFile(filepath.Join(s.dataDir, "term.dat"), data); err != nil {
			return fmt.Errorf("persist raft term: %w", err)
		}
	}
	s.currentTerm = term
	s.votedFor = votedFor
	return nil
}

// State returns the current node state.
func (s *NodeState) State() uint8 {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return s.state
}

// SetState sets the node state.
func (s *NodeState) SetState(state uint8) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.state = state
}

// IsLeader returns true if this node is the leader.
func (s *NodeState) IsLeader() bool {
	return s.State() == StateLeader
}

// IsFollower returns true if this node is a follower.
func (s *NodeState) IsFollower() bool {
	return s.State() == StateFollower
}

// IsCandidate returns true if this node is a candidate.
func (s *NodeState) IsCandidate() bool {
	return s.State() == StateCandidate
}

// CommitIndex returns the commit index.
func (s *NodeState) CommitIndex() uint64 {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return s.commitIndex
}

// SetCommitIndex sets the commit index.
func (s *NodeState) SetCommitIndex(index uint64) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.commitIndex = index
}

// LastApplied returns the last applied index.
func (s *NodeState) LastApplied() uint64 {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return s.lastApplied
}

// SetLastApplied sets the last applied index in memory. PersistLastApplied
// writes it to disk.
func (s *NodeState) SetLastApplied(index uint64) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.lastApplied = index
}

// PersistLastApplied saves the last applied index to disk atomically. The write
// is synced, so call it once per batch of applied entries, not per entry.
func (s *NodeState) PersistLastApplied() error {
	s.mu.RLock()
	defer s.mu.RUnlock()
	if s.dataDir == "" {
		return nil
	}
	data := make([]byte, 8)
	binary.LittleEndian.PutUint64(data, s.lastApplied)
	if err := fsutil.WriteFile(filepath.Join(s.dataDir, "last_applied.dat"), data); err != nil {
		return fmt.Errorf("persist raft last applied index: %w", err)
	}
	return nil
}

// LeaderID returns the current leader's ID.
func (s *NodeState) LeaderID() uint64 {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return s.leaderID
}

// SetLeaderID sets the leader ID.
func (s *NodeState) SetLeaderID(id uint64) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.leaderID = id
}

// Log returns the Raft log.
func (s *NodeState) Log() *RaftLog {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return s.log
}

// LastHeartbeat returns the time of last heartbeat.
func (s *NodeState) LastHeartbeat() time.Time {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return s.lastHeartbeat
}

// SetLastHeartbeat sets the last heartbeat time.
func (s *NodeState) SetLastHeartbeat(t time.Time) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.lastHeartbeat = t
}

// GetNextIndex returns the next index for a peer.
func (s *NodeState) GetNextIndex(peerID uint64) uint64 {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return s.nextIndex[peerID]
}

// SetNextIndex sets the next index for a peer.
func (s *NodeState) SetNextIndex(peerID uint64, index uint64) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.nextIndex[peerID] = index
}

// GetMatchIndex returns the match index for a peer.
func (s *NodeState) GetMatchIndex(peerID uint64) uint64 {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return s.matchIndex[peerID]
}

// SetMatchIndex sets the match index for a peer.
func (s *NodeState) SetMatchIndex(peerID uint64, index uint64) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.matchIndex[peerID] = index
}

// InitLeaderState initializes leader-specific state after election.
func (s *NodeState) InitLeaderState(peers []*Peer) {
	// Get lastIndex before acquiring lock to avoid deadlock with RaftLog.mu
	lastIndex := s.log.LastIndex()

	s.mu.Lock()
	defer s.mu.Unlock()

	for _, peer := range peers {
		s.nextIndex[peer.ID] = lastIndex + 1
		s.matchIndex[peer.ID] = 0
	}
}

// BecomeFollower steps down to follower state for term. A newer term is
// persisted and clears the vote; the vote of the current term is kept. A stale
// term is ignored. On an error the node steps down but keeps its old term.
func (s *NodeState) BecomeFollower(term uint64) error {
	s.mu.Lock()
	defer s.mu.Unlock()

	if term < s.currentTerm {
		return nil
	}
	s.state = StateFollower
	if term == s.currentTerm {
		return nil
	}
	return s.storeTermAndVote(term, 0)
}

// BecomeCandidate starts an election: it persists the next term with a vote
// for nodeID and then transitions to candidate state. On an error the node is
// a follower in its old term.
func (s *NodeState) BecomeCandidate(nodeID uint64) (uint64, error) {
	s.mu.Lock()
	defer s.mu.Unlock()

	if err := s.storeTermAndVote(s.currentTerm+1, nodeID); err != nil {
		s.state = StateFollower
		return s.currentTerm, err
	}
	s.state = StateCandidate
	s.leaderID = 0
	return s.currentTerm, nil
}

// BecomeLeader transitions to leader state.
func (s *NodeState) BecomeLeader(nodeID uint64) {
	s.mu.Lock()
	defer s.mu.Unlock()

	s.state = StateLeader
	s.leaderID = nodeID
}

// AppendEntry appends an entry to the log.
// AppendEntry appends an entry to the log.
func (s *NodeState) AppendEntry(entry *LogEntry) {
	// Append to log first (RaftLog has its own lock)
	s.log.Append(entry)
}

// GetMatchIndexes returns a copy of all match indexes.
func (s *NodeState) GetMatchIndexes() map[uint64]uint64 {
	s.mu.RLock()
	defer s.mu.RUnlock()

	result := make(map[uint64]uint64, len(s.matchIndex))
	for k, v := range s.matchIndex {
		result[k] = v
	}
	return result
}
