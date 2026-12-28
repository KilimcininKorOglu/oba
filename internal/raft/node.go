package raft

import (
	"fmt"
	"math/rand"
	"sync"
	"sync/atomic"
	"time"
)

// Logger interface for Raft logging
type Logger interface {
	Debug(msg string, args ...any)
	Info(msg string, args ...any)
	Warn(msg string, args ...any)
	Error(msg string, args ...any)
}

// defaultLogger is a no-op logger
type defaultLogger struct{}

func (l *defaultLogger) Debug(msg string, args ...any) {}
func (l *defaultLogger) Info(msg string, args ...any)  {}
func (l *defaultLogger) Warn(msg string, args ...any)  {}
func (l *defaultLogger) Error(msg string, args ...any) {}

// StateMachine defines the interface for applying Raft commands.
type StateMachine interface {
	// Apply applies a command to the state machine.
	Apply(cmd *Command) error

	// Snapshot creates a snapshot of the current state.
	Snapshot() ([]byte, error)

	// Restore restores state from a snapshot.
	Restore(data []byte) error
}

// Node represents a Raft node in the cluster.
type Node struct {
	// Configuration
	id     uint64
	config *NodeConfig

	// State
	state *NodeState

	// Cluster
	peers map[uint64]*Peer

	// Components
	transport    Transport
	stateMachine StateMachine
	logger       Logger

	// Channels
	proposeCh     chan *proposeRequest
	stopCh        chan struct{}
	applyNotifyCh chan struct{}

	// Pending proposals waiting for commit
	pendingMu        sync.Mutex
	pendingProposals map[uint64]*proposeRequest

	// Timers
	electionTimer  *time.Timer
	heartbeatTimer *time.Timer

	// Status
	running atomic.Int32

	// onLeading runs in its own goroutine when the first entry of this node's
	// term as the leader is applied. It is set before Start.
	onLeading func()

	// storeForwarded stores a log entry of another node on the leader. It is set
	// before Start.
	storeForwarded func(data []byte) error

	// tasks counts the goroutines of the node, so that Stop can wait for them.
	tasks sync.WaitGroup

	mu sync.RWMutex
}

type proposeRequest struct {
	cmd    *Command
	result chan error
}

// NewNode creates a new Raft node.
func NewNode(cfg *NodeConfig, sm StateMachine, transport Transport) (*Node, error) {
	if err := cfg.Validate(); err != nil {
		return nil, err
	}

	var state *NodeState
	var err error

	// Create state with disk persistence if dataDir is set
	if cfg.DataDir != "" {
		state, err = NewNodeStateWithDir(cfg.DataDir)
		if err != nil {
			return nil, err
		}
	} else {
		state = NewNodeState()
	}

	n := &Node{
		id:               cfg.ID,
		config:           cfg,
		state:            state,
		peers:            make(map[uint64]*Peer),
		transport:        transport,
		stateMachine:     sm,
		logger:           &defaultLogger{},
		proposeCh:        make(chan *proposeRequest, 256),
		stopCh:           make(chan struct{}),
		applyNotifyCh:    make(chan struct{}, 1),
		pendingProposals: make(map[uint64]*proposeRequest),
	}

	// Add peers
	for _, p := range cfg.Peers {
		if p.ID != cfg.ID {
			n.peers[p.ID] = p
		}
	}

	return n, nil
}

// SetLogger sets the logger for the node.
func (n *Node) SetLogger(logger Logger) {
	n.logger = logger
}

// ID returns the node's ID.
func (n *Node) ID() uint64 {
	return n.id
}

// State returns the current state (Follower, Candidate, Leader).
func (n *Node) State() uint8 {
	return n.state.State()
}

// IsLeader returns true if this node is the leader.
func (n *Node) IsLeader() bool {
	return n.state.IsLeader()
}

// Term returns the current term.
func (n *Node) Term() uint64 {
	return n.state.CurrentTerm()
}

// LeaderID returns the current leader's ID (0 if unknown).
func (n *Node) LeaderID() uint64 {
	return n.state.LeaderID()
}

// CommitIndex returns the commit index.
func (n *Node) CommitIndex() uint64 {
	return n.state.CommitIndex()
}

// LastApplied returns the last applied index.
func (n *Node) LastApplied() uint64 {
	return n.state.LastApplied()
}

// Start starts the Raft node.
func (n *Node) Start() error {
	if !n.running.CompareAndSwap(0, 1) {
		return nil // Already running
	}

	// Start transport listener
	if n.transport != nil {
		if err := n.transport.Listen(n.handleRPC); err != nil {
			n.running.Store(0)
			return err
		}
	}

	// Start main loop
	n.tasks.Go(n.run)

	// Start apply loop
	n.tasks.Go(n.applyLoop)

	return nil
}

// Stop stops the Raft node and waits until it uses the state machine and its
// files no more. An apply that runs is finished first.
func (n *Node) Stop() {
	n.shutdown()
	n.tasks.Wait()
}

// shutdown tells the goroutines of the node to end.
func (n *Node) shutdown() {
	if !n.running.CompareAndSwap(1, 0) {
		return // Not running
	}

	close(n.stopCh)
	if n.transport == nil {
		return
	}
	if err := n.transport.Close(); err != nil {
		n.logger.Warn("raft transport not closed cleanly", "error", err)
	}
}

// Propose proposes a new command to be replicated.
// Only the leader can accept proposals.
func (n *Node) Propose(cmd *Command) error {
	if !n.IsLeader() {
		return ErrNotLeader
	}

	req := &proposeRequest{
		cmd:    cmd,
		result: make(chan error, 1),
	}

	select {
	case n.proposeCh <- req:
	case <-n.stopCh:
		return ErrNodeStopped
	}

	select {
	case err := <-req.result:
		return err
	case <-n.stopCh:
		return ErrNodeStopped
	}
}

// run is the main loop for the Raft node.
func (n *Node) run() {
	n.resetElectionTimer()

	for {
		select {
		case <-n.stopCh:
			return
		default:
		}

		switch n.State() {
		case StateFollower:
			n.runFollower()
		case StateCandidate:
			n.runCandidate()
		case StateLeader:
			n.runLeader()
		}
	}
}

func (n *Node) runFollower() {
	for n.State() == StateFollower {
		select {
		case <-n.stopCh:
			return
		case <-n.electionTimer.C:
			n.startElection()
			return
		case req := <-n.proposeCh:
			// The node lost the leadership after Propose checked it.
			req.result <- ErrNotLeader
		}
	}
}

func (n *Node) runCandidate() {
	term := n.state.CurrentTerm()
	lastLogIndex := n.state.Log().LastIndex()
	lastLogTerm := n.state.Log().LastTerm()

	// Single node cluster - become leader immediately
	if len(n.peers) == 0 {
		n.becomeLeader()
		return
	}

	voteCh := n.requestVotes(term, lastLogIndex, lastLogTerm)
	n.resetElectionTimer()
	votes := 1 // Vote for self
	votesNeeded := (len(n.peers)+1)/2 + 1

	// A lost election waits for the timer too: its random timeout is what lets
	// one candidate get ahead of the others.
	for {
		select {
		case <-n.stopCh:
			return
		case <-n.electionTimer.C:
			n.startElection()
			return
		case req := <-n.proposeCh:
			req.result <- ErrNotLeader
		case granted := <-voteCh:
			if n.State() != StateCandidate {
				return // State changed
			}
			if granted {
				votes++
			}
			if votes >= votesNeeded {
				n.becomeLeader()
				return
			}
		}
	}
}

// requestVotes asks every peer for its vote in term. Each peer sends exactly
// one result on the returned channel.
func (n *Node) requestVotes(term, lastLogIndex, lastLogTerm uint64) <-chan bool {
	voteCh := make(chan bool, len(n.peers))

	for peerID := range n.peers {
		n.tasks.Go(func() {
			args := &RequestVoteArgs{
				Term:         term,
				CandidateID:  n.id,
				LastLogIndex: lastLogIndex,
				LastLogTerm:  lastLogTerm,
			}

			reply, err := n.sendRequestVote(peerID, args)
			if err != nil {
				voteCh <- false
				return
			}

			if reply.Term > term {
				n.stepDown(reply.Term)
				voteCh <- false
				return
			}

			voteCh <- reply.VoteGranted
		})
	}

	return voteCh
}

// startElection moves the node to candidate state in a new term. When the term
// cannot be persisted, the node stays a follower and retries after the next
// election timeout.
func (n *Node) startElection() {
	if _, err := n.state.BecomeCandidate(n.id); err != nil {
		n.logger.Error("election not started", "error", err)
		n.resetElectionTimer()
	}
}

// stepDown moves the node to follower state for term and reports whether the
// node could adopt the term.
func (n *Node) stepDown(term uint64) bool {
	if err := n.state.BecomeFollower(term); err != nil {
		n.logger.Error("newer term not adopted", "term", term, "error", err)
		return false
	}
	return true
}

// persistLastApplied saves the last applied index. A failure only makes the
// next start apply more entries again, so the node logs it and continues.
func (n *Node) persistLastApplied() {
	if err := n.state.PersistLastApplied(); err != nil {
		n.logger.Error("last applied index not saved", "error", err)
	}
}

func (n *Node) runLeader() {
	// Send initial heartbeat
	n.broadcastAppendEntries()
	n.resetHeartbeatTimer()

	for n.State() == StateLeader {
		select {
		case <-n.stopCh:
			// Cancel all pending proposals
			n.cancelPendingProposals(ErrNodeStopped)
			return
		case <-n.heartbeatTimer.C:
			n.broadcastAppendEntries()
			n.resetHeartbeatTimer()
		case req := <-n.proposeCh:
			if n.State() != StateLeader {
				req.result <- ErrNotLeader
				continue
			}
			n.appendProposal(req)
		}
	}
	// The election timer ran out while the node led. Without a new timeout the
	// node would stand at once and disturb the election of the next leader.
	n.resetElectionTimer()

	// No longer leader - cancel pending proposals
	n.cancelPendingProposals(ErrNotLeader)
}

func (n *Node) becomeLeader() {
	n.logger.Info("became leader", "nodeId", n.id, "term", n.state.CurrentTerm())
	n.state.BecomeLeader(n.id)

	// Initialize leader state
	peers := make([]*Peer, 0, len(n.peers))
	for _, p := range n.peers {
		peers = append(peers, p)
	}
	n.state.InitLeaderState(peers)

	// Append noop entry to establish leadership
	entry := &LogEntry{
		Index: n.state.Log().LastIndex() + 1,
		Term:  n.state.CurrentTerm(),
		Type:  LogEntryNoop,
	}
	if err := n.state.AppendEntry(entry); err != nil {
		// A leader that cannot write its log cannot commit anything.
		n.logger.Error("leadership given up", "term", entry.Term, "error", err)
		n.state.SetLeaderID(0)
		n.stepDown(entry.Term)
		n.resetElectionTimer()
		return
	}
	// A single node has no reply that would commit the entry.
	n.updateCommitIndex()
}

func (n *Node) resetElectionTimer() {
	timeout := n.randomElectionTimeout()
	if n.electionTimer == nil {
		n.electionTimer = time.NewTimer(timeout)
	} else {
		// Stop the timer and drain the channel if needed
		if !n.electionTimer.Stop() {
			select {
			case <-n.electionTimer.C:
			default:
			}
		}
		n.electionTimer.Reset(timeout)
	}
}

func (n *Node) resetHeartbeatTimer() {
	if n.heartbeatTimer == nil {
		n.heartbeatTimer = time.NewTimer(n.config.HeartbeatTimeout)
	} else {
		// Stop the timer and drain the channel if needed
		if !n.heartbeatTimer.Stop() {
			select {
			case <-n.heartbeatTimer.C:
			default:
			}
		}
		n.heartbeatTimer.Reset(n.config.HeartbeatTimeout)
	}
}

func (n *Node) randomElectionTimeout() time.Duration {
	jitter := rand.Int63n(int64(n.config.ElectionTimeout)) // #nosec G404 -- only spreads elections over time
	return n.config.ElectionTimeout + time.Duration(jitter)
}

// handleRPC handles incoming RPC messages.
func (n *Node) handleRPC(msgType uint8, data []byte) []byte {
	switch msgType {
	case RPCRequestVote:
		return n.handleRequestVote(data)
	case RPCAppendEntries:
		return n.handleAppendEntries(data)
	case RPCInstallSnapshot:
		return n.handleInstallSnapshot(data)
	case RPCForwardLog:
		return n.handleForwardLog(data)
	default:
		return nil
	}
}

func (n *Node) handleRequestVote(data []byte) []byte {
	args, err := DeserializeRequestVoteArgs(data)
	if err != nil {
		return (&RequestVoteReply{Term: n.Term()}).Serialize()
	}

	reply := &RequestVoteReply{Term: n.Term()}

	// Reply false if term < currentTerm
	if args.Term < n.Term() {
		return reply.Serialize()
	}

	// Update term if needed
	if args.Term > n.Term() {
		if !n.stepDown(args.Term) {
			return reply.Serialize()
		}
		reply.Term = args.Term
	}

	// Check if we can vote for this candidate
	if n.grantVote(args) {
		reply.VoteGranted = true
		n.resetElectionTimer()
	}

	return reply.Serialize()
}

// grantVote votes for the candidate when its log is at least as up-to-date as
// the node's log and reports whether the vote was recorded. Candidate ID 0
// means "no vote" on disk, so it never gets one.
func (n *Node) grantVote(args *RequestVoteArgs) bool {
	lastLogIndex := n.state.Log().LastIndex()
	lastLogTerm := n.state.Log().LastTerm()
	if args.CandidateID == 0 || args.LastLogTerm < lastLogTerm ||
		(args.LastLogTerm == lastLogTerm && args.LastLogIndex < lastLogIndex) {
		return false
	}

	granted, err := n.state.SetVotedFor(args.Term, args.CandidateID)
	if err != nil {
		n.logger.Error("vote not granted", "candidate", args.CandidateID, "term", args.Term, "error", err)
	}
	return granted
}

func (n *Node) handleAppendEntries(data []byte) []byte {
	args, err := DeserializeAppendEntriesArgs(data)
	if err != nil {
		return (&AppendEntriesReply{Term: n.Term()}).Serialize()
	}

	reply := &AppendEntriesReply{Term: n.Term()}

	// Reply false if term < currentTerm
	if args.Term < n.Term() {
		return reply.Serialize()
	}

	// Update term if needed
	if args.Term > n.Term() {
		if !n.stepDown(args.Term) {
			return reply.Serialize()
		}
		reply.Term = args.Term
	} else if n.State() == StateCandidate {
		// Valid leader exists, step down
		n.stepDown(args.Term)
	}

	// Reset election timer (valid leader)
	n.resetElectionTimer()
	n.state.SetLeaderID(args.LeaderID)

	if !n.checkPrevEntry(args, reply) {
		return reply.Serialize()
	}
	if err := n.appendEntries(args); err != nil {
		// Without Success the leader sends the entries again.
		n.logger.Error("entries not accepted", "leader", args.LeaderID, "error", err)
		return reply.Serialize()
	}

	// Only the entries up to the last one of this message are known to match
	// the leader's log. Entries after it can be left from an older term.
	lastMatched := args.PrevLogIndex + uint64(len(args.Entries))
	if newCommit := min(args.LeaderCommit, lastMatched); newCommit > n.state.CommitIndex() {
		n.state.SetCommitIndex(newCommit)
		n.notifyApply()
	}

	reply.Success = true
	return reply.Serialize()
}

// checkPrevEntry reports whether the log holds the entry before the new ones.
// If not, it sets the conflict fields of reply.
func (n *Node) checkPrevEntry(args *AppendEntriesArgs, reply *AppendEntriesReply) bool {
	log := n.state.Log()
	if args.PrevLogIndex == 0 {
		return true
	}
	if args.PrevLogIndex > log.LastIndex() {
		reply.ConflictIndex = log.LastIndex() + 1
		return false
	}
	term := log.TermAt(args.PrevLogIndex)
	if term == args.PrevLogTerm {
		return true
	}

	// Report the first index of the conflicting term
	first := args.PrevLogIndex
	for first > 1 && log.TermAt(first-1) == term {
		first--
	}
	reply.ConflictTerm = term
	reply.ConflictIndex = first
	return false
}

// appendEntries adds the entries of the leader to the log. It stops at the
// first entry that could not be written.
func (n *Node) appendEntries(args *AppendEntriesArgs) error {
	log := n.state.Log()
	for i, entry := range args.Entries {
		index := args.PrevLogIndex + uint64(i) + 1
		if entry.Index != index {
			return fmt.Errorf("%w: got entry %d, want %d", ErrLogCorrupted, entry.Index, index)
		}
		if index <= log.LastIndex() {
			if log.TermAt(index) == entry.Term {
				continue
			}
			log.TruncateFrom(index)
		}
		if err := n.state.AppendEntry(entry); err != nil {
			return err
		}
	}
	return nil
}

func (n *Node) handleInstallSnapshot(data []byte) []byte {
	args, err := DeserializeInstallSnapshotArgs(data)
	if err != nil {
		return (&InstallSnapshotReply{Term: n.Term()}).Serialize()
	}

	reply := &InstallSnapshotReply{Term: n.Term()}

	// Reply if term < currentTerm
	if args.Term < n.Term() {
		return reply.Serialize()
	}

	// Update term if needed
	if args.Term > n.Term() {
		if !n.stepDown(args.Term) {
			return reply.Serialize()
		}
		reply.Term = args.Term
	}

	n.resetElectionTimer()
	n.state.SetLeaderID(args.LeaderID)

	// Apply snapshot to state machine
	if n.stateMachine != nil {
		if err := n.stateMachine.Restore(args.Data); err != nil {
			n.logger.Error("failed to restore snapshot", "error", err)
			return reply.Serialize()
		}
		n.logger.Info("snapshot restored successfully", "lastIncludedIndex", args.LastIncludedIndex)
	}

	// Update state - set both commit and applied to snapshot's last index
	// This prevents re-applying old log entries
	n.state.SetCommitIndex(args.LastIncludedIndex)
	n.notifyApply()
	n.state.SetLastApplied(args.LastIncludedIndex)
	n.persistLastApplied()

	// Truncate log entries that are included in the snapshot
	n.state.Log().TruncateBefore(args.LastIncludedIndex + 1)

	return reply.Serialize()
}

func (n *Node) sendRequestVote(peerID uint64, args *RequestVoteArgs) (*RequestVoteReply, error) {
	data := args.Serialize()
	resp, err := n.transport.Send(peerID, RPCRequestVote, data)
	if err != nil {
		return nil, err
	}
	return DeserializeRequestVoteReply(resp)
}

func (n *Node) sendAppendEntries(peerID uint64, args *AppendEntriesArgs) (*AppendEntriesReply, error) {
	data := args.Serialize()
	resp, err := n.transport.Send(peerID, RPCAppendEntries, data)
	if err != nil {
		return nil, err
	}
	return DeserializeAppendEntriesReply(resp)
}

// broadcastAppendEntries sends AppendEntries to all peers.
func (n *Node) broadcastAppendEntries() {
	for peerID := range n.peers {
		n.tasks.Go(func() { n.replicateTo(peerID) })
	}
}

func (n *Node) replicateTo(peerID uint64) {
	if n.State() != StateLeader {
		return
	}

	nextIndex := n.state.GetNextIndex(peerID)
	prevLogIndex := nextIndex - 1
	prevLogTerm := n.state.Log().TermAt(prevLogIndex)

	// Get entries to send
	entries := n.state.Log().batchFrom(nextIndex)

	args := &AppendEntriesArgs{
		Term:         n.Term(),
		LeaderID:     n.id,
		PrevLogIndex: prevLogIndex,
		PrevLogTerm:  prevLogTerm,
		Entries:      entries,
		LeaderCommit: n.state.CommitIndex(),
	}

	reply, err := n.sendAppendEntries(peerID, args)
	if err != nil {
		return
	}

	if reply.Term > n.Term() {
		n.stepDown(reply.Term)
		return
	}

	if reply.Success {
		n.state.SetNextIndex(peerID, nextIndex+uint64(len(entries)))
		n.state.SetMatchIndex(peerID, nextIndex+uint64(len(entries))-1)
		n.updateCommitIndex()
	} else {
		// Decrement nextIndex and retry
		if reply.ConflictTerm > 0 {
			n.state.SetNextIndex(peerID, reply.ConflictIndex)
		} else {
			newNext := n.state.GetNextIndex(peerID)
			if newNext > 1 {
				n.state.SetNextIndex(peerID, newNext-1)
			}
		}
	}
}

// updateCommitIndex updates commitIndex based on matchIndex.
func (n *Node) updateCommitIndex() {
	log := n.state.Log()
	currentTerm := n.Term()

	// Single node cluster - commit immediately
	if len(n.peers) == 0 {
		for idx := log.LastIndex(); idx > n.state.CommitIndex(); idx-- {
			if log.TermAt(idx) == currentTerm {
				n.state.SetCommitIndex(idx)
				n.notifyApply()
				break
			}
		}
		return
	}

	// Find the highest index replicated on majority
	for idx := log.LastIndex(); idx > n.state.CommitIndex(); idx-- {
		if log.TermAt(idx) != currentTerm {
			continue
		}

		count := 1 // Self
		matchIndexes := n.state.GetMatchIndexes()
		for _, matchIdx := range matchIndexes {
			if matchIdx >= idx {
				count++
			}
		}

		if count > (len(n.peers)+1)/2 {
			n.state.SetCommitIndex(idx)
			n.notifyApply()
			break
		}
	}
}

// appendProposal appends the command of req to the log and replicates it. The
// result of req follows when the entry is applied, or at once when the command
// cannot be written to the log.
func (n *Node) appendProposal(req *proposeRequest) {
	data, err := req.cmd.Serialize()
	if err != nil {
		req.result <- err
		return
	}
	entry := &LogEntry{
		Index:   n.state.Log().LastIndex() + 1,
		Term:    n.Term(),
		Type:    LogEntryCommand,
		Command: data,
	}

	// Track the proposal first: a heartbeat can replicate the entry, and the
	// apply loop can apply it, as soon as it is in the log.
	n.pendingMu.Lock()
	n.pendingProposals[entry.Index] = req
	n.pendingMu.Unlock()

	if err := n.state.AppendEntry(entry); err != nil {
		n.logger.Error("proposal rejected", "index", entry.Index, "error", err)
		n.notifyProposalApplied(entry.Index, err)
		return
	}

	// Update commit index (for single node, commits immediately)
	n.updateCommitIndex()

	// Replicate to peers
	n.broadcastAppendEntries()
}

// notifyProposalApplied resolves a pending proposal with apply result.
func (n *Node) notifyProposalApplied(index uint64, applyErr error) {
	n.pendingMu.Lock()
	defer n.pendingMu.Unlock()

	req, ok := n.pendingProposals[index]
	if !ok {
		return
	}
	req.result <- applyErr
	delete(n.pendingProposals, index)
}

// cancelPendingProposals cancels all pending proposals with the given error.
func (n *Node) cancelPendingProposals(err error) {
	n.pendingMu.Lock()
	defer n.pendingMu.Unlock()

	for index, req := range n.pendingProposals {
		req.result <- err
		delete(n.pendingProposals, index)
	}
}

// notifyApply wakes the apply loop.
func (n *Node) notifyApply() {
	select {
	case n.applyNotifyCh <- struct{}{}:
	default:
	}
}

// applyLoop applies committed entries to the state machine. A fatal apply error
// stops the node.
func (n *Node) applyLoop() {
	n.logger.Info("applyLoop started")
	for {
		if !n.applyCommitted() {
			n.shutdown()
			return
		}
		select {
		case <-n.applyNotifyCh:
		case <-n.stopCh:
			return
		}
	}
}

func (n *Node) isRunning() bool {
	return n.running.Load() == 1
}

// applyCommitted applies the entries that are committed but not applied. It
// returns false after a fatal error.
func (n *Node) applyCommitted() bool {
	commitIndex := n.state.CommitIndex()
	lastApplied := n.state.LastApplied()
	if lastApplied >= commitIndex {
		return true
	}
	n.logger.Info("applyLoop: replaying", "commitIndex", commitIndex, "lastApplied", lastApplied)
	defer n.persistLastApplied()

	for index := lastApplied + 1; index <= commitIndex && n.isRunning(); index++ {
		entry, err := n.state.Log().Get(index)
		if err != nil {
			n.logger.Error("applyLoop: failed to get entry", "index", index, "error", err)
			return true
		}
		if !n.applyEntry(index, entry) {
			return false
		}
	}
	return true
}

// applyEntry applies one entry and resolves its proposal. It returns false
// after a fatal error.
func (n *Node) applyEntry(index uint64, entry *LogEntry) bool {
	err := n.applyCommand(entry)
	switch ApplyResultFromError(err) {
	case ApplyResultFatal:
		n.logger.Error("applyLoop: fatal apply failure, stopping node", "index", index, "error", err)
		n.notifyProposalApplied(index, err)
		return false
	case ApplyResultRejectConflict:
		n.logger.Warn("applyLoop: rejected command", "index", index, "error", err)
	case ApplyResultIdempotent:
		n.logger.Info("applyLoop: idempotent apply", "index", index)
		err = nil
	}
	n.state.SetLastApplied(index)
	n.notifyProposalApplied(index, err)
	n.notifyLeading(entry)
	return true
}

// notifyLeading starts onLeading when entry is the one that a new leader appends
// at the start of its term. All earlier entries are applied then.
func (n *Node) notifyLeading(entry *LogEntry) {
	if n.onLeading != nil && entry.Type == LogEntryNoop && entry.Term == n.Term() && n.IsLeader() {
		n.tasks.Go(n.onLeading)
	}
}

// waitLeaderReady waits until this leader has applied an entry of its own term,
// and so all entries of the earlier leaders.
func (n *Node) waitLeaderReady(timeout time.Duration) error {
	deadline := time.After(timeout)
	ticker := time.NewTicker(10 * time.Millisecond)
	defer ticker.Stop()

	for n.IsLeader() {
		if n.leaderReady() {
			return nil
		}
		select {
		case <-ticker.C:
		case <-deadline:
			return ErrLeaderNotReady
		case <-n.stopCh:
			return ErrNodeStopped
		}
	}
	return ErrNotLeader
}

func (n *Node) applyCommand(entry *LogEntry) error {
	if entry.Type != LogEntryCommand || n.stateMachine == nil {
		return nil
	}
	cmd, err := DeserializeCommand(entry.Command)
	if err != nil {
		return err
	}
	return n.stateMachine.Apply(cmd)
}

// GetPeers returns the list of peers.
func (n *Node) GetPeers() []*Peer {
	n.mu.RLock()
	defer n.mu.RUnlock()

	peers := make([]*Peer, 0, len(n.peers))
	for _, p := range n.peers {
		peers = append(peers, p)
	}
	return peers
}
