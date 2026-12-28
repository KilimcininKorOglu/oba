package raft

import (
	"fmt"
	"sync"
	"time"
)

const (
	// snapshotChunkSize limits the data in one message of a snapshot transfer.
	snapshotChunkSize = 1024 * 1024

	// snapshotPoll is the pause before the leader asks again whether a follower
	// has installed a snapshot.
	snapshotPoll = 100 * time.Millisecond

	// snapshotRetry is the pause after a failed transfer. A node of an older
	// version cannot take a snapshot, so the transfer fails until its upgrade.
	snapshotRetry = 2 * time.Second
)

// snapshotTransfers holds the snapshots that a node sends and receives.
type snapshotTransfers struct {
	mu       sync.Mutex
	sending  map[uint64]bool // the peers that get a snapshot now
	incoming *incomingSnapshot
}

// incomingSnapshot is a snapshot that arrives in chunks.
type incomingSnapshot struct {
	from     SnapshotChunk // the first chunk, without its data
	raw      []byte
	complete bool // the apply loop installs it
}

// logKept returns how many entries stay in the log behind a snapshot. A follower
// that is only a little behind then still gets entries and not the snapshot.
func (n *Node) logKept() uint64 {
	return n.config.SnapshotInterval / 10
}

// openSnapshot makes the state of a starting node agree with its snapshot. A
// node saves a snapshot before it changes the log, so after a crash the log can
// still hold entries that the snapshot replaced.
func (n *Node) openSnapshot() error {
	snapshot, err := n.snapshot.load()
	if err != nil {
		return err
	}
	base := n.state.Log().BaseIndex()
	if snapshot == nil {
		if base > 0 {
			return fmt.Errorf("%w: the raft log starts after entry %d, but there is no snapshot", ErrLogCorrupted, base)
		}
		return nil
	}
	if base > snapshot.Index {
		return fmt.Errorf("%w: the raft log starts after entry %d, but the snapshot ends at entry %d",
			ErrLogCorrupted, base, snapshot.Index)
	}
	if err := n.alignLog(snapshot); err != nil {
		return err
	}
	n.snapshotIndex = snapshot.Index
	n.state.advanceTo(max(snapshot.Index, n.state.LastApplied()))
	return nil
}

// alignLog drops the entries that the snapshot replaces.
func (n *Node) alignLog(snapshot *Snapshot) error {
	return n.state.Log().Compact(snapshot.Index, snapshot.Term, n.logKept())
}

// restoreState rebuilds an empty state machine from the snapshot. The apply loop
// then applies the committed entries after it.
func (n *Node) restoreState() error {
	n.state.SetLastApplied(0)
	snapshot, err := n.snapshot.load()
	if err != nil || snapshot == nil {
		return err
	}
	if err := n.stateMachine.Restore(snapshot.Data); err != nil {
		return fmt.Errorf("restore the raft snapshot: %w", err)
	}
	n.state.SetLastApplied(snapshot.Index)
	return nil
}

// snapshotIfDue takes a snapshot when enough entries were applied since the last
// one. It runs in the apply loop, so the state machine stands exactly at the
// last applied entry. A failure keeps the log as it is.
func (n *Node) snapshotIfDue() {
	index := n.state.LastApplied()
	interval := n.config.SnapshotInterval
	if interval == 0 || n.snapshot.path == "" || index < n.snapshotIndex+interval {
		return
	}
	n.snapshotIndex = index // After a failure the next try comes one interval later.
	if err := n.takeSnapshot(index); err != nil {
		n.logger.Error("raft snapshot failed", "index", index, "error", err)
	}
}

func (n *Node) takeSnapshot(index uint64) error {
	data, err := n.stateMachine.Snapshot()
	if err != nil {
		return err
	}
	snapshot := &Snapshot{Index: index, Term: n.state.Log().TermAt(index), Data: data}
	if err := n.snapshot.save(snapshot); err != nil {
		return err
	}
	n.logger.Info("raft snapshot saved", "index", index, "bytes", len(data))
	return n.alignLog(snapshot)
}

// startSnapshot sends the snapshot to a peer in the background, unless the peer
// already gets it.
func (n *Node) startSnapshot(peerID uint64) {
	n.transfers.mu.Lock()
	defer n.transfers.mu.Unlock()
	if n.transfers.sending[peerID] {
		return
	}
	n.transfers.sending[peerID] = true
	n.tasks.Go(func() {
		if err := n.sendSnapshot(peerID); err != nil {
			n.logger.Warn("raft snapshot not delivered", "peer", peerID, "error", err)
			n.pause(snapshotRetry)
		}
		n.transfers.mu.Lock()
		defer n.transfers.mu.Unlock()
		delete(n.transfers.sending, peerID)
	})
}

// pause waits for d. It returns false when the node stops.
func (n *Node) pause(d time.Duration) bool {
	select {
	case <-time.After(d):
		return true
	case <-n.stopCh:
		return false
	}
}

// sendSnapshot sends the snapshot in chunks and waits until the peer has
// installed it. The peer answers each chunk with the offset it needs next, so a
// transfer continues where an earlier one ended.
func (n *Node) sendSnapshot(peerID uint64) error {
	raw, snapshot, err := n.snapshot.read()
	if err != nil {
		return err
	}
	n.logger.Info("sending raft snapshot", "peer", peerID, "index", snapshot.Index, "bytes", len(raw))

	term, size, offset := n.Term(), uint64(len(raw)), uint64(0)
	for n.IsLeader() && n.Term() == term {
		end := min(offset+snapshotChunkSize, size)
		reply, err := n.sendSnapshotChunk(peerID, &SnapshotChunk{
			Term: term, LeaderID: n.id, Index: snapshot.Index, SnapshotTerm: snapshot.Term,
			Size: size, Offset: offset, Data: raw[offset:end],
		})
		if err != nil {
			return err
		}
		if reply.Term > term {
			n.stepDown(reply.Term)
			return nil
		}
		if reply.Installed {
			n.state.SetNextIndex(peerID, snapshot.Index+1)
			return nil
		}
		waits := reply.Next == offset || reply.Next >= size
		offset = min(reply.Next, size)
		if waits && !n.pause(snapshotPoll) {
			return nil
		}
	}
	return nil
}

func (n *Node) sendSnapshotChunk(peerID uint64, chunk *SnapshotChunk) (*SnapshotChunkReply, error) {
	data, err := n.transport.SendAlone(peerID, RPCSnapshotChunk, chunk.Serialize())
	if err != nil {
		return nil, err
	}
	return DeserializeSnapshotChunkReply(data)
}

func (n *Node) handleSnapshotChunk(data []byte) []byte {
	chunk, err := DeserializeSnapshotChunk(data)
	if err != nil {
		return (&SnapshotChunkReply{Term: n.Term()}).Serialize()
	}
	if !n.followLeader(chunk.Term, chunk.LeaderID) {
		return (&SnapshotChunkReply{Term: n.Term()}).Serialize()
	}
	if n.state.LastApplied() >= chunk.Index {
		return (&SnapshotChunkReply{Term: n.Term(), Installed: true}).Serialize()
	}
	return (&SnapshotChunkReply{Term: n.Term(), Next: n.receiveChunk(chunk)}).Serialize()
}

// receiveChunk adds the chunk to the incoming snapshot and returns the offset
// that is needed next.
func (n *Node) receiveChunk(chunk *SnapshotChunk) uint64 {
	n.transfers.mu.Lock()
	defer n.transfers.mu.Unlock()

	in := n.transfers.incoming
	if in == nil || !in.complete && !in.from.sameSnapshot(chunk) {
		in = &incomingSnapshot{from: *chunk}
		in.from.Data = nil
		n.transfers.incoming = in
	}
	if in.complete {
		// The apply loop still installs a snapshot, maybe the one of an earlier
		// leader. The leader asks again until that is done.
		return chunk.Offset
	}
	if chunk.Offset == uint64(len(in.raw)) {
		in.raw = append(in.raw, chunk.Data...)
	}
	if uint64(len(in.raw)) >= chunk.Size {
		in.complete = true
		n.notifyApply()
	}
	return uint64(len(in.raw))
}

// completeSnapshot returns the incoming snapshot when all chunks have arrived.
// Nothing changes it from then on.
func (n *Node) completeSnapshot() *incomingSnapshot {
	n.transfers.mu.Lock()
	defer n.transfers.mu.Unlock()
	if in := n.transfers.incoming; in != nil && in.complete {
		return in
	}
	return nil
}

// installReceived installs a snapshot from the leader when one has arrived. It
// runs in the apply loop, so no entry is applied meanwhile. It returns false
// after a fatal error.
func (n *Node) installReceived() bool {
	in := n.completeSnapshot()
	if in == nil {
		return true
	}
	defer func() {
		n.transfers.mu.Lock()
		defer n.transfers.mu.Unlock()
		n.transfers.incoming = nil
	}()

	snapshot, err := decodeSnapshot(in.raw)
	if err != nil {
		// Two leaders can have different snapshots of the same entry.
		n.logger.Warn("raft snapshot refused", "leader", in.from.LeaderID, "error", err)
		return true
	}
	if snapshot.Index <= n.state.LastApplied() {
		return true
	}
	if err := n.snapshot.save(snapshot); err != nil {
		n.logger.Error("raft snapshot not saved", "index", snapshot.Index, "error", err)
		return true
	}
	if err := n.install(snapshot); err != nil {
		// The next start installs the saved snapshot from the beginning.
		n.logger.Error("raft snapshot not installed, stopping node", "index", snapshot.Index, "error", err)
		return false
	}
	n.logger.Info("raft snapshot installed", "index", snapshot.Index, "bytes", len(in.raw))
	return true
}

func (n *Node) install(snapshot *Snapshot) error {
	if err := n.stateMachine.Restore(snapshot.Data); err != nil {
		return err
	}
	if err := n.alignLog(snapshot); err != nil {
		return err
	}
	n.snapshotIndex = snapshot.Index
	n.state.advanceTo(snapshot.Index)
	n.persistLastApplied()
	return nil
}
