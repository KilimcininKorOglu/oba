package raft

import (
	"cmp"
	"errors"
	"fmt"
	"strings"
	"sync"
	"time"

	"github.com/KilimcininKorOglu/oba/internal/config"
	"github.com/KilimcininKorOglu/oba/internal/logging"
	"github.com/KilimcininKorOglu/oba/internal/storage"
)

// leaderReadyTimeout limits how long an ACL change waits for a new leader.
const leaderReadyTimeout = 5 * time.Second

// ClusterBackend wraps a storage engine with Raft consensus for cluster mode.
// Write operations are routed through Raft for replication.
// Read operations can be served locally or from leader based on consistency requirements.
type ClusterBackend struct {
	engine       storage.StorageEngine
	logEngine    storage.StorageEngine
	stateMachine *ObaDBStateMachine
	node         *Node
	config       *config.ClusterConfig
	transport    *TCPTransport
	logger       Logger

	// Config and ACL appliers for replication
	configApplier ConfigApplier
	aclApplier    ACLApplier

	mu    sync.RWMutex
	aclMu sync.Mutex // one ACL change at a time
}

// ClusterBackendConfig holds configuration for ClusterBackend.
type ClusterBackendConfig struct {
	Engine        storage.StorageEngine
	ClusterConfig *config.ClusterConfig

	// OnLeading runs each time this node leads the cluster and has applied all
	// entries of the earlier leaders. It may write through the backend.
	OnLeading func()
}

// NewClusterBackend creates a new cluster-aware backend.
func NewClusterBackend(cfg *ClusterBackendConfig) (*ClusterBackend, error) {
	if cfg.Engine == nil {
		return nil, errors.New("storage engine required")
	}
	if cfg.ClusterConfig == nil || !cfg.ClusterConfig.Enabled {
		return nil, errors.New("cluster config required and must be enabled")
	}

	cc := cfg.ClusterConfig

	// Create peer address map
	peerAddrs := make(map[uint64]string)
	for _, p := range cc.Peers {
		if p.ID != cc.NodeID {
			peerAddrs[p.ID] = p.Addr
		}
	}

	// Create transport
	transport := NewTCPTransport(cc.RaftAddr, peerAddrs)

	// Create state machine
	stateMachine := NewObaDBStateMachine(cfg.Engine)

	// Create Raft node config
	peers := make([]*Peer, len(cc.Peers))
	for i, p := range cc.Peers {
		peers[i] = &Peer{ID: p.ID, Addr: p.Addr}
	}

	nodeCfg := &NodeConfig{
		ID:               cc.NodeID,
		Addr:             cc.RaftAddr,
		Peers:            peers,
		ElectionTimeout:  cmp.Or(cc.ElectionTimeout, 150*time.Millisecond),
		HeartbeatTimeout: cmp.Or(cc.HeartbeatTimeout, 50*time.Millisecond),
		DataDir:          cc.DataDir,
		SnapshotInterval: cc.SnapshotInterval,
	}

	// Create Raft node
	node, err := NewNode(nodeCfg, stateMachine, transport)
	if err != nil {
		return nil, err
	}

	node.onLeading = cfg.OnLeading

	cb := &ClusterBackend{
		engine:       cfg.Engine,
		stateMachine: stateMachine,
		node:         node,
		config:       cc,
		transport:    transport,
		logger:       &defaultLogger{},
	}

	return cb, nil
}

// SetLogger sets the logger for the cluster backend.
func (cb *ClusterBackend) SetLogger(logger Logger) {
	cb.mu.Lock()
	defer cb.mu.Unlock()
	cb.logger = logger
	cb.node.SetLogger(logger)
	cb.transport.SetLogger(logger)
}

// SetLogEngine sets the log database engine for multi-database replication.
func (cb *ClusterBackend) SetLogEngine(engine storage.StorageEngine) {
	cb.mu.Lock()
	defer cb.mu.Unlock()
	cb.logEngine = engine
	cb.stateMachine.SetLogEngine(engine)
}

// SetConfigApplier sets the config applier for config replication.
func (cb *ClusterBackend) SetConfigApplier(applier ConfigApplier) {
	cb.mu.Lock()
	defer cb.mu.Unlock()
	cb.configApplier = applier
	cb.stateMachine.SetConfigApplier(applier)
}

// SetACLApplier sets the ACL applier for ACL replication.
func (cb *ClusterBackend) SetACLApplier(applier ACLApplier) {
	cb.mu.Lock()
	defer cb.mu.Unlock()
	cb.aclApplier = applier
	cb.stateMachine.SetACLApplier(applier)
}

// Start starts the cluster backend and Raft node.
// It rebuilds the main database from the latest snapshot and the log entries
// after it. Set the log engine and the config and ACL appliers before.
func (cb *ClusterBackend) Start() error {
	if err := cb.stateMachine.ClearMainEngine(); err != nil {
		return fmt.Errorf("failed to clear main engine: %w", err)
	}
	if err := cb.node.restoreState(); err != nil {
		return err
	}
	return cb.node.Start()
}

// Stop stops the cluster backend and Raft node.
func (cb *ClusterBackend) Stop() {
	cb.node.Stop()
}

// IsLeader returns true if this node is the cluster leader.
func (cb *ClusterBackend) IsLeader() bool {
	return cb.node.IsLeader()
}

// LeaderID returns the current leader's node ID.
func (cb *ClusterBackend) LeaderID() uint64 {
	return cb.node.LeaderID()
}

// LeaderAddr returns the current leader's address.
func (cb *ClusterBackend) LeaderAddr() string {
	leaderID := cb.node.LeaderID()
	if leaderID == 0 {
		return ""
	}

	for _, p := range cb.config.Peers {
		if p.ID == leaderID {
			return p.Addr
		}
	}
	return ""
}

// NodeID returns this node's ID.
func (cb *ClusterBackend) NodeID() uint64 {
	return cb.node.ID()
}

// Term returns the current Raft term.
func (cb *ClusterBackend) Term() uint64 {
	return cb.node.Term()
}

// State returns the current node state as string.
func (cb *ClusterBackend) State() string {
	return StateString(cb.node.State())
}

// CommitIndex returns the current commit index.
func (cb *ClusterBackend) CommitIndex() uint64 {
	return cb.node.CommitIndex()
}

// Put stores an entry through Raft consensus.
// Only the leader can accept writes.
func (cb *ClusterBackend) Put(entry *storage.Entry) error {
	if !cb.IsLeader() {
		return ErrNotLeader
	}

	// Check uid uniqueness before proposing to Raft
	if err := cb.checkUIDUnique(entry); err != nil {
		return err
	}

	cmd, err := CreatePutCommand(entry)
	if err != nil {
		return err
	}
	return cb.node.Propose(cmd)
}

// Delete removes an entry through Raft consensus.
// Only the leader can accept writes.
func (cb *ClusterBackend) Delete(dn string) error {
	if !cb.IsLeader() {
		return ErrNotLeader
	}

	cmd := CreateDeleteCommand(dn)
	return cb.node.Propose(cmd)
}

// ModifyDN renames an entry through Raft consensus.
// Only the leader can accept writes.
func (cb *ClusterBackend) ModifyDN(oldDN string, newEntry *storage.Entry) error {
	if !cb.IsLeader() {
		return ErrNotLeader
	}

	cmd, err := CreateModifyDNCommand(oldDN, newEntry)
	if err != nil {
		return err
	}
	return cb.node.Propose(cmd)
}

// PutLog stores a log entry through Raft consensus.
// Only the leader can accept writes.
func (cb *ClusterBackend) PutLog(entry *storage.Entry) error {
	if !cb.IsLeader() {
		return ErrNotLeader
	}

	cmd, err := CreatePutCommandForDB(entry, DBLog)
	if err != nil {
		return err
	}
	return cb.node.Propose(cmd)
}

// DeleteLogs removes the log entries up to the ID upTo on all nodes.
// Only the leader can accept writes.
func (cb *ClusterBackend) DeleteLogs(upTo uint64) error {
	if !cb.IsLeader() {
		return ErrNotLeader
	}

	cmd := CreateDeleteCommandForDB(logging.EntryDN(upTo), DBLog)
	return cb.node.Propose(cmd)
}

// DropLogs removes the log entries up to the ID upTo on this node only. Each
// node keeps its log database within its own limit.
func (cb *ClusterBackend) DropLogs(upTo uint64) error {
	return cb.stateMachine.DropLogs(upTo)
}

// SetOnLogStored sets the function that learns the ID of each new log entry. It
// runs in the apply loop and must not wait. Call it before Start.
func (cb *ClusterBackend) SetOnLogStored(stored func(id uint64)) {
	cb.stateMachine.onLogStored = stored
}

// Get retrieves an entry from local storage.
// Reads are served locally for performance.
func (cb *ClusterBackend) Get(dn string) (*storage.Entry, error) {
	var entry *storage.Entry
	err := storage.View(cb.engine, func(tx any) error {
		var err error
		entry, err = cb.engine.Get(tx, dn)
		return err
	})
	if err != nil {
		return nil, err
	}
	return entry, nil
}

// Search searches entries from local storage.
// Reads are served locally for performance.
func (cb *ClusterBackend) Search(baseDN string, scope storage.Scope) storage.Iterator {
	tx, err := cb.engine.Begin()
	if err != nil {
		return &emptyIterator{err: err}
	}
	return storage.NewTxIterator(cb.engine, tx, cb.engine.SearchByDN(tx, baseDN, scope))
}

// ClusterStatus returns the current cluster status.
type ClusterStatus struct {
	NodeID      uint64       `json:"nodeId"`
	State       string       `json:"state"`
	Term        uint64       `json:"term"`
	LeaderID    uint64       `json:"leaderId"`
	LeaderAddr  string       `json:"leaderAddr"`
	CommitIndex uint64       `json:"commitIndex"`
	LastApplied uint64       `json:"lastApplied"`
	Peers       []PeerStatus `json:"peers"`
}

// PeerStatus represents a peer's status.
type PeerStatus struct {
	ID   uint64 `json:"id"`
	Addr string `json:"addr"`
}

// Status returns the current cluster status.
func (cb *ClusterBackend) Status() *ClusterStatus {
	status := &ClusterStatus{
		NodeID:      cb.node.ID(),
		State:       StateString(cb.node.State()),
		Term:        cb.node.Term(),
		LeaderID:    cb.node.LeaderID(),
		LeaderAddr:  cb.LeaderAddr(),
		CommitIndex: cb.node.CommitIndex(),
		LastApplied: cb.node.LastApplied(),
		Peers:       make([]PeerStatus, 0, len(cb.config.Peers)),
	}

	for _, p := range cb.config.Peers {
		status.Peers = append(status.Peers, PeerStatus{
			ID:   p.ID,
			Addr: p.Addr,
		})
	}

	return status
}

// emptyIterator is returned when an error occurs before iteration.
type emptyIterator struct {
	err error
}

func (i *emptyIterator) Next() bool            { return false }
func (i *emptyIterator) Entry() *storage.Entry { return nil }
func (i *emptyIterator) Error() error          { return i.err }
func (i *emptyIterator) Close()                {}

// ProposeConfigChange proposes a config change through Raft consensus.
// Only the leader can accept config changes.
func (cb *ClusterBackend) ProposeConfigChange(section string, data map[string]string, version uint64) error {
	if !cb.IsLeader() {
		return ErrNotLeader
	}

	cmd, err := CreateConfigUpdateCommand(section, data, version)
	if err != nil {
		return err
	}

	return cb.node.Propose(cmd)
}

// ProposeACL writes the complete rules that change returns to the Raft log. A
// node reads its ACL file before it replays the log, so a command such as
// "delete rule 3" could mean another rule after a restart. The complete rules
// mean the same on every node and after every restart.
//
// change starts from the current rules, so changes run one after another, and a
// new leader first applies everything that the earlier leaders wrote.
func (cb *ClusterBackend) ProposeACL(change func() (*ACLCommand, error)) error {
	cb.aclMu.Lock()
	defer cb.aclMu.Unlock()

	if err := cb.node.waitLeaderReady(leaderReadyTimeout); err != nil {
		return err
	}
	rules, err := change()
	if err != nil {
		return err
	}
	cmd, err := CreateACLFullUpdateCommand(rules.Rules, rules.DefaultPolicy, rules.Version)
	if err != nil {
		return err
	}
	return cb.node.Propose(cmd)
}

// checkUIDUnique checks if the uid attribute value is unique across all entries.
// This is called before proposing a Put command to Raft.
func (cb *ClusterBackend) checkUIDUnique(entry *storage.Entry) error {
	if entry == nil {
		return nil
	}

	uidValue := extractCanonicalUID(entry.Attributes)
	if uidValue == "" {
		return nil // No uid attribute, nothing to check
	}
	if !isUsersSubtreeDN(entry.DN) {
		return nil // UID uniqueness is enforced for user entries under ou=users
	}

	// Scan full subtree to include all users.
	duplicateDN := ""
	err := forEachEntry(cb.engine, func(existing *storage.Entry) {
		if existing.DN != entry.DN && isUsersSubtreeDN(existing.DN) &&
			extractCanonicalUID(existing.Attributes) == uidValue {
			duplicateDN = existing.DN
		}
	})
	if err != nil {
		cb.logger.Error("checkUIDUnique: scan failed", "error", err)
		return err
	}
	if duplicateDN != "" {
		cb.logger.Info("checkUIDUnique: duplicate found", "existingDN", duplicateDN, "entryDN", entry.DN)
		return ErrUIDNotUnique
	}
	return nil
}

func extractCanonicalUID(attrs map[string][][]byte) string {
	for name, values := range attrs {
		if strings.ToLower(name) != "uid" {
			continue
		}
		for _, raw := range values {
			if len(raw) == 0 {
				continue
			}
			uid := strings.ToLower(strings.TrimSpace(string(raw)))
			if uid != "" {
				return uid
			}
		}
	}
	return ""
}

func isUsersSubtreeDN(dn string) bool {
	normalized := strings.ToLower(strings.TrimSpace(dn))
	if normalized == "" {
		return false
	}
	// Prefix with comma so both "uid=x,ou=users,..." and "ou=users,..." match.
	return strings.Contains(","+normalized, ",ou=users,")
}

// ErrUIDNotUnique is returned when trying to add an entry with a duplicate uid.
var ErrUIDNotUnique = errors.New("uid attribute value is not unique")
