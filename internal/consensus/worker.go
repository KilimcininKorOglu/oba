package consensus

import (
	"context"
	"errors"
	"fmt"
	"io"
)

// runWorker runs one task after the other. Each task returns a function that
// the loop runs with the result.
func (n *Node) runWorker() {
	for {
		select {
		case <-n.ctx.Done():
			return
		case task := <-n.worker:
			finish := task()
			n.post(func() {
				n.working = false
				finish()
			})
		}
	}
}

// assign gives the worker its next task: a waiting one, or the next entries.
func (n *Node) assign() {
	if n.working || n.log.failed != nil {
		return
	}
	var task func() func()
	if len(n.tasks) > 0 {
		task, n.tasks = n.tasks[0], n.tasks[1:]
	} else if entries := n.core.Committed(n.applied, maxApplyBytes); len(entries) > 0 {
		task = func() func() { return n.apply(entries) }
	}
	if task == nil {
		return
	}
	select {
	case n.worker <- task:
		n.working = true
	case <-n.ctx.Done():
	}
}

// apply applies entries. The worker runs it.
func (n *Node) apply(entries []Entry) func() {
	changes := make([]Applied, len(entries))
	for i, entry := range entries {
		changes[i].Position = Position{Index: entry.Index, Term: entry.Term}
		switch entry.Kind {
		case EntryCommand:
			changes[i].Command = entry.Data
		case EntryMembers:
			members, err := decodeMembers(entry.Data)
			if err != nil {
				return func() { n.fail(err) }
			}
			changes[i].Members = members
		}
	}
	results, err := n.config.Machine.Apply(changes)
	if err == nil && len(results) != len(changes) {
		err = fmt.Errorf("%d results for %d entries", len(results), len(changes))
	}
	if err != nil {
		return func() { n.fail(fmt.Errorf("apply the entries from %d on: %w", entries[0].Index, err)) }
	}
	return func() {
		n.reached(changes[len(changes)-1].Index)
		for i, change := range changes {
			n.deliver(change.Position, results[i])
		}
	}
}

// deliver gives the result of an entry to the caller that waits for it.
func (n *Node) deliver(position Position, result any) {
	w, exists := n.waiting[position.Index]
	if !exists {
		return
	}
	delete(n.waiting, position.Index)
	if w.term != position.Term {
		w.result <- outcome{err: ErrNotLeader} // Another entry took the place.
		return
	}
	w.result <- outcome{value: result}
}

// reached notes the last applied entry. The status shows it before any caller goes
// on, because the caller can read the status at once.
func (n *Node) reached(index uint64) {
	n.applied = index
	status := *n.status.Load()
	status.Applied = index
	n.status.Store(&status)
	for reached, wanted := range n.reaching {
		if wanted <= index {
			close(reached)
			delete(n.reaching, reached)
		}
	}
}

// shrink shortens the log when it is long. The data must be on the disk first.
func (n *Node) shrink() {
	base := n.core.log.base.Index
	keep := n.config.SnapshotInterval // Members that are a little behind need them.
	if n.log.Size() > maxLogBytes {
		keep = 0
	}
	if n.shrinks || n.applied <= base+2*keep {
		return
	}
	n.shrinks = true
	index := n.applied
	n.tasks = append(n.tasks, func() func() {
		err := n.config.Machine.Sync()
		return func() {
			n.shrinks = false
			if err != nil {
				n.fail(fmt.Errorf("sync the data: %w", err))
				return
			}
			n.core.Compact(index - keep)
			if err := n.log.Replace(n.core.Disk()); err != nil {
				n.fail(err)
			}
		}
	})
}

// sendSnapshot sends the data of this node to a member that is far behind.
func (n *Node) sendSnapshot(to Member, m Message) {
	n.tasks = append(n.tasks, func() func() {
		snapshot, err := n.config.Machine.Snapshot()
		return func() {
			if err != nil {
				n.fail(fmt.Errorf("read the data for member %d: %w", to.ID, err))
				return
			}
			n.wg.Go(func() { n.transferSnapshot(to, m, snapshot) })
		}
	})
}

func (n *Node) transferSnapshot(to Member, m Message, snapshot Snapshot) {
	m.Prev = snapshot.Position()
	index := m.Prev.Index
	n.config.Logger.Info("sending the whole data to a cluster member", "member", to.ID, "index", index)
	err := n.config.Transport.SendSnapshot(n.ctx, to, m, snapshot)
	if err = errors.Join(err, snapshot.Close()); err != nil {
		n.config.Logger.Warn("cluster member did not get the data", "member", to.ID, "error", err)
		index = 0
	}
	n.post(func() { n.core.SnapshotDone(to.ID, index) })
}

// ReceiveSnapshot takes the data that another node sends with a message of the
// kind MsgSnapshot. It returns nil when the node has the data.
func (n *Node) ReceiveSnapshot(ctx context.Context, m Message, r io.Reader) error {
	if !n.receiving.TryLock() {
		return errors.New("consensus: the node gets other data now")
	}
	defer n.receiving.Unlock()

	incoming, err := n.config.Machine.Receive(r)
	if err != nil {
		return err
	}
	done := make(chan error, 1)
	posted := n.post(func() {
		n.core.Step(m)
		// The sender can be an old leader. Its data holds only committed entries, so
		// it is right in any case. The term must be on the disk before the data.
		n.tasks = append(n.tasks, func() func() { return n.install(incoming, done) })
	})
	if !posted {
		return errors.Join(ErrStopped, incoming.Discard())
	}
	select {
	case err := <-done:
		return err
	case <-ctx.Done():
		return ctx.Err()
	case <-n.ended:
		return ErrStopped
	}
}

// install replaces the data when the new one is further. The worker runs it.
func (n *Node) install(incoming Incoming, done chan<- error) func() {
	position, members := incoming.Position(), incoming.Members()
	present, _, err := n.config.Machine.State()
	if err != nil || present.Index >= position.Index {
		err = errors.Join(err, incoming.Discard())
		return func() {
			done <- err
			n.core.NeedsData(position) // It tells the leader what the node has.
		}
	}
	if err := incoming.Install(); err != nil {
		return func() {
			done <- err
			n.fail(fmt.Errorf("replace the data: %w", err))
		}
	}
	return func() {
		done <- nil
		n.reached(position.Index)
		if n.core.NeedsData(position) {
			n.core.Restore(position, members)
			if err := n.log.Replace(n.core.Disk()); err != nil {
				n.fail(err)
			}
		}
		n.config.Logger.Info("took the whole data of the cluster", "index", position.Index)
	}
}
