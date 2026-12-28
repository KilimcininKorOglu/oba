// Package value defines how settings that can change at runtime are kept.
//
// A file of the operator gives the first values. A change through the API is
// stored in the database, which every server of a cluster has. From then on the
// stored value counts and not the file. Only a server without other members
// takes a later edit of its file as a change, because the files of several
// servers can differ. FileNote finds such an edit, also one that the operator
// made while the server did not run.
package value

import "sync"

// Store keeps one value. All servers of a cluster see the same one.
type Store interface {
	// Value returns the stored value, or nil.
	Value() ([]byte, error)

	// Handle sets how changes of the value are made, and returns the function
	// that has one made. In a cluster the leader makes the changes of all
	// servers. The function returns when this server has the new value.
	Handle(handler Handler) (submit func(change []byte) error)

	// Replace stores what build makes of the present value, which is nil when
	// there is none. No other change comes in between. After an error of build
	// nothing is different. It is only for a server without other members.
	Replace(build func(stored []byte) ([]byte, error)) error

	// SoleServer returns the ID of this server while it has no other members,
	// and 0 in a cluster.
	SoleServer() uint64
}

// Handler makes the changes of a value.
type Handler struct {
	// Apply returns the value after the change. Stored is nil when there is none.
	Apply func(stored, change []byte) ([]byte, error)

	// Refresh makes the stored value current. It runs before the change is
	// confirmed, so the leader already obeys a change that a client knows.
	Refresh func() error

	// Errors are the errors that callers of the submit function look for.
	Errors []error
}

// FileNote tells what the file of a server held when the server last used or
// wrote it.
type FileNote struct {
	Server  uint64 `json:"server"`
	Content string `json:"content"`
}

// Edited tells if the file changed since the note. A note of another server, or
// one from a time with several members, says nothing about this file.
func (n FileNote) Edited(now FileNote) bool {
	return now.Server != 0 && n.Server == now.Server && n.Content != now.Content
}

// Memory is a Store for one process.
type Memory struct {
	mu   sync.Mutex
	data []byte
}

// Value implements Store.
func (m *Memory) Value() ([]byte, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.data, nil
}

// Handle implements Store.
func (m *Memory) Handle(handler Handler) func(change []byte) error {
	return func(change []byte) error {
		err := m.Replace(func(stored []byte) ([]byte, error) { return handler.Apply(stored, change) })
		if err != nil {
			return err
		}
		return handler.Refresh()
	}
}

// Replace implements Store.
func (m *Memory) Replace(build func(stored []byte) ([]byte, error)) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	data, err := build(m.data)
	if err != nil {
		return err
	}
	m.data = data
	return nil
}

// SoleServer implements Store.
func (m *Memory) SoleServer() uint64 { return 1 }
