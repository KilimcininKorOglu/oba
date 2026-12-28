package consensus

import (
	"context"
	"io"
)

// Applied is an entry that a StateMachine must apply.
type Applied struct {
	Position

	// Command is the data of the entry. It is nil for an entry that carries no
	// command. The machine still stores its position.
	Command []byte

	// Members, when not nil, are the members from this entry on.
	Members Members
}

// StateMachine holds the data. The node calls all methods except Receive from
// one goroutine at a time.
type StateMachine interface {
	// State returns the last applied position and the members there. Both are
	// zero for new data.
	State() (Position, Members, error)

	// Apply applies the entries in their order and returns one result for each.
	// The position must be stored together with the change. The change does not
	// need to be on the disk, because the log can repeat it. An error stops the
	// node.
	Apply(entries []Applied) ([]any, error)

	// Sync puts everything that was applied on the disk.
	Sync() error

	// Snapshot returns the present data. Later changes do not alter it, and it is
	// read while Apply runs.
	Snapshot() (Snapshot, error)

	// Receive reads the data of another node and keeps it beside the present
	// data. It runs while Apply runs.
	Receive(r io.Reader) (Incoming, error)
}

// Snapshot is the data of a node at one position.
type Snapshot interface {
	io.WriterTo
	Position() Position
	Close() error
}

// Incoming is the complete data of another node that waits to be used.
type Incoming interface {
	Position() Position
	Members() Members

	// Install replaces the present data. When it returns, the new data is on the
	// disk. After a crash, either the old or the new data is there.
	Install() error

	// Discard removes the waiting data.
	Discard() error
}

// Transport carries messages to other nodes.
type Transport interface {
	// Send sends a message, or drops it. It never blocks. The address of the
	// member can be empty when this node does not know the member yet.
	Send(to Member, m Message)

	// SendSnapshot sends a message of the kind MsgSnapshot with the data. It
	// returns nil only after the other node took the data.
	SendSnapshot(ctx context.Context, to Member, m Message, data io.WriterTo) error
}

// Logger writes the events of the node.
type Logger interface {
	Info(msg string, keysAndValues ...any)
	Warn(msg string, keysAndValues ...any)
	Error(msg string, keysAndValues ...any)
}
