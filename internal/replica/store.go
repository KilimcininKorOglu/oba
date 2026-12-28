package replica

import (
	"context"
	"crypto/rand"
	"errors"
	"fmt"
	"time"

	"github.com/KilimcininKorOglu/oba/internal/consensus"
	"github.com/KilimcininKorOglu/oba/internal/storage"
	"github.com/KilimcininKorOglu/oba/internal/storage/engine"
)

// leaderTimeout is how long a write waits for a leader.
const leaderTimeout = 10 * time.Second

var (
	// ErrUnavailable means that no leader took the write. It has no effect.
	ErrUnavailable = errors.New("replica: no leader takes writes now")

	// ErrUnknown means that the result of a write is not known. It can still
	// take effect.
	ErrUnknown = errors.New("replica: the result of the write is not known")
)

// Store is the way of all writes to the database.
type Store struct {
	*Machine
	node  *consensus.Node
	locks *locks
}

// Open starts the node of a database. The configuration needs no machine.
func Open(db *engine.ObaDB, listener Listener, config consensus.Config) (*Store, error) {
	machine, err := NewMachine(db, listener)
	if err != nil {
		return nil, err
	}
	config.Machine = machine
	node, err := consensus.Start(config)
	if err != nil {
		return nil, err
	}
	return &Store{Machine: machine, node: node, locks: newLocks()}, nil
}

// Status is the state of a server in its cluster.
type Status = consensus.NodeStatus

// Status returns the present state. A server whose node stopped knows no leader.
func (s *Store) Status() Status {
	status := s.node.Status()
	select {
	case <-s.node.Done():
		status.Role, status.Leader, status.Ready = consensus.Follower, 0, false
	default:
	}
	return status
}

// SoleServer returns the ID of this server while it is the only member, and 0 in
// a cluster.
func (s *Store) SoleServer() uint64 {
	status := s.node.Status()
	if len(status.Members) == 1 && status.Members[0].ID == status.ID {
		return status.ID
	}
	return 0
}

// Data returns the database for reading.
func (s *Store) Data() storage.Reader { return s.db }

// Close stops the node. The caller closes the database after it.
func (s *Store) Close() error { return s.node.Stop() }

// Write changes the entry or the value with this name. Build checks the change
// against the present data and returns the operation. No other write of the same
// name comes between build and the result.
func (s *Store) Write(ctx context.Context, name string, build func() (Operation, error)) error {
	return s.write(ctx, s.locks.one(name), build)
}

// WriteTree is a Write that can change every entry, such as a move.
func (s *Store) WriteTree(ctx context.Context, build func() (Operation, error)) error {
	return s.write(ctx, s.locks.all(), build)
}

// write releases the lock only when the fate of the command is known, so ctx
// ends only the wait for a leader.
func (s *Store) write(ctx context.Context, unlock func(), build func() (Operation, error)) error {
	defer unlock()
	term, err := s.leaderTerm(ctx)
	if err != nil {
		return err
	}
	operation, err := build()
	if err != nil {
		return err
	}
	command := Command{Operation: operation}
	if _, err := rand.Read(command.ID[:]); err != nil {
		return err
	}
	result, _, err := s.node.Propose(context.WithoutCancel(ctx), term, command.Encode())
	switch {
	case errors.Is(err, consensus.ErrUnknown):
		return fmt.Errorf("%w: %w", ErrUnknown, err)
	case err != nil:
		return fmt.Errorf("%w: %w", ErrUnavailable, err)
	}
	refusal, ok := result.(Refusal)
	if !ok {
		return fmt.Errorf("replica: unexpected result %v of a command", result)
	}
	return refusal.Err()
}

// leaderTerm waits until this server is a leader that knows every confirmed
// change, and returns its term. The term must come before the check of a change:
// when another leader ruled since then, the command is refused.
func (s *Store) leaderTerm(ctx context.Context) (uint64, error) {
	ctx, cancel := context.WithTimeout(ctx, leaderTimeout)
	defer cancel()
	ticker := time.NewTicker(10 * time.Millisecond)
	defer ticker.Stop()
	for {
		if status := s.node.Status(); status.Ready {
			return status.Term, nil
		}
		select {
		case <-ticker.C:
		case <-s.node.Done():
			return 0, fmt.Errorf("%w: %w", ErrUnavailable, consensus.ErrStopped)
		case <-ctx.Done():
			return 0, fmt.Errorf("%w: %w", ErrUnavailable, ctx.Err())
		}
	}
}
