package replica

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"strings"
	"sync"

	"github.com/KilimcininKorOglu/oba/internal/consensus"
	"github.com/KilimcininKorOglu/oba/internal/schema"
	"github.com/KilimcininKorOglu/oba/internal/storage/engine"
	"github.com/KilimcininKorOglu/oba/internal/storage/stream"
	"github.com/KilimcininKorOglu/oba/internal/wire"
)

// Names of the values that the machine keeps next to the entries.
const (
	positionName  = "position"
	membersName   = "members"
	setPrefix     = "set/"
	loginPrefix   = "login/"
	requestPrefix = "request/"
	historyName   = "history"
	changePrefix  = "change/"
)

// SchemaName is the name of the value from which the database builds its schema.
// It takes effect with the command that sets it.
var SchemaName = strings.TrimPrefix(engine.SchemaValue, setPrefix)

// Changes are what one command changed.
type Changes struct {
	Entries []stream.ChangeEvent
	Values  []string // Names of Set
}

// Listener learns about changes. The machine calls it in the order of the log
// and before the sender of the command gets the result. It must not block.
type Listener interface {
	Changed(changes Changes)

	// Replaced tells that the whole content is new.
	Replaced()
}

// Machine applies the commands of the log to the database. It implements
// consensus.StateMachine.
type Machine struct {
	db       *engine.ObaDB
	listener Listener
	results  *results

	keptChanges int

	// The lock keeps Try and the start of ReadHistory apart from everything that
	// changes the database.
	mu      sync.Mutex
	damaged error // Why the database can differ from the others, or nil
	history History
}

var _ consensus.StateMachine = (*Machine)(nil)

// NewMachine returns the machine of a database. Nothing else may write to it.
func NewMachine(db *engine.ObaDB, listener Listener) (*Machine, error) {
	m := &Machine{db: db, listener: listener, results: newResults(keptResults), keptChanges: keptChanges}
	if err := m.load(); err != nil {
		return nil, err
	}
	return m, nil
}

// load reads what the machine keeps in the memory.
func (m *Machine) load() error {
	history, err := loadHistory(m.db)
	if err := errors.Join(err, m.results.load(m.db)); err != nil {
		return err
	}
	m.history = history
	return nil
}

// Value returns what Set stored under a name.
func (m *Machine) Value(name string) ([]byte, bool, error) {
	return m.db.Value(nil, setPrefix+name)
}

// Login returns what SetLogin stored for an entry, or nil.
func (m *Machine) Login(key schema.Key) ([]byte, error) {
	state, _, err := m.db.Value(nil, loginName(key))
	return state, err
}

// Logins returns what SetLogin stored, by the key of the entry.
func (m *Machine) Logins() (map[schema.Key][]byte, error) {
	stored, err := m.db.Values(loginPrefix)
	if err != nil {
		return nil, err
	}
	logins := make(map[schema.Key][]byte, len(stored))
	for name, state := range stored {
		logins[schema.Key(strings.TrimPrefix(name, loginPrefix))] = state
	}
	return logins, nil
}

// loginName returns the name of the value with the failed logins of an entry.
func loginName(key schema.Key) string { return loginPrefix + string(key) }

// State implements consensus.StateMachine.
func (m *Machine) State() (consensus.Position, consensus.Members, error) {
	return readState(func(name string) ([]byte, bool, error) { return m.db.Value(nil, name) })
}

// readState reads the position and the members. New data has none.
func readState(value func(name string) ([]byte, bool, error)) (consensus.Position, consensus.Members, error) {
	var position consensus.Position
	data, exists, err := value(positionName)
	if err != nil || !exists {
		return position, nil, err
	}
	r := wire.NewReader(data)
	position = consensus.Position{Index: r.Uint(), Term: r.Uint()}
	if err := r.Done(); err != nil {
		return consensus.Position{}, nil, fmt.Errorf("stored position: %w", err)
	}
	data, exists, err = value(membersName)
	if err != nil || !exists {
		return position, nil, err
	}
	var members consensus.Members
	if err := json.Unmarshal(data, &members); err != nil {
		return consensus.Position{}, nil, fmt.Errorf("stored members: %w", err)
	}
	return position, members, nil
}

// Apply implements consensus.StateMachine. The result of a command is a Refusal.
func (m *Machine) Apply(entries []consensus.Applied) ([]any, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.damaged != nil {
		return nil, m.damaged
	}
	applied := make([]any, len(entries))
	for i, entry := range entries {
		result, err := m.applyEntry(entry)
		if err != nil {
			return nil, fmt.Errorf("apply entry %d: %w", entry.Index, err)
		}
		applied[i] = result
	}
	return applied, nil
}

func (m *Machine) applyEntry(entry consensus.Applied) (any, error) {
	if entry.Command == nil {
		return nil, m.commit(entry, func(any) error { return nil })
	}
	command, err := DecodeCommand(entry.Command)
	if err != nil {
		return nil, err
	}
	if answer, known := m.results.find(command.ID); known {
		return answer.result, m.commit(entry, func(any) error { return nil })
	}
	return m.applyCommand(entry, command)
}

func (m *Machine) applyCommand(entry consensus.Applied, command Command) (Refusal, error) {
	c := &change{db: m.db, index: entry.Index}
	answer := keptResult{index: entry.Index, id: command.ID, result: Accepted}
	history := m.history
	err := m.commit(entry, func(tx any) error {
		c.tx = tx
		if err := command.Operation.apply(c); err != nil {
			return err
		}
		var err error
		if history, err = m.storeHistory(c, command.ID); err != nil {
			return err
		}
		answer.reply = c.reply
		return m.results.store(m.db, tx, answer)
	})
	if err != nil {
		refusal, known := refusalOf(err)
		if !known {
			return Accepted, err
		}
		// The change is gone. Only the position and the answer remain.
		answer.result, answer.reply = refusal, nil
		if err := m.commit(entry, func(tx any) error { return m.results.store(m.db, tx, answer) }); err != nil {
			return Accepted, err
		}
	}
	m.results.keep(answer)
	if answer.result == Accepted {
		history.Position = entry.Index
		m.history = history
		m.listener.Changed(c.done)
	}
	return answer.result, nil
}

// commit runs fn in one transaction with the position of the entry.
func (m *Machine) commit(entry consensus.Applied, fn func(tx any) error) error {
	tx, err := m.db.Begin()
	if err != nil {
		return err
	}
	if err := errors.Join(fn(tx), m.storeState(tx, entry)); err != nil {
		if undoErr := m.db.Rollback(tx); undoErr != nil {
			// The refusal inside err must not hide that the database is damaged.
			return fmt.Errorf("take back %q: %w", err.Error(), undoErr)
		}
		return err
	}
	if err := m.db.CommitLazy(tx); err != nil {
		return err
	}
	m.history.Position = entry.Index
	return nil
}

func (m *Machine) storeState(tx any, entry consensus.Applied) error {
	w := &wire.Writer{}
	w.Uint(entry.Index)
	w.Uint(entry.Term)
	err := m.db.SetValue(tx, positionName, w.Data())
	if entry.Members == nil {
		return err
	}
	members, encodeErr := json.Marshal(entry.Members)
	return errors.Join(err, encodeErr, m.db.SetValue(tx, membersName, members))
}

// Sync implements consensus.StateMachine.
func (m *Machine) Sync() error { return m.db.Sync() }

// image is the content of a database at one position.
type image struct {
	*engine.Image
	position consensus.Position
	members  consensus.Members
}

func newImage(content *engine.Image) (*image, error) {
	position, members, err := readState(func(name string) ([]byte, bool, error) {
		value, exists := content.Value(name)
		return value, exists, nil
	})
	if err != nil {
		return nil, err
	}
	return &image{Image: content, position: position, members: members}, nil
}

func (i *image) Position() consensus.Position { return i.position }

// Close implements consensus.Snapshot. The memory is all that an image holds.
func (i *image) Close() error { return nil }

// Snapshot implements consensus.StateMachine.
func (m *Machine) Snapshot() (consensus.Snapshot, error) {
	content, err := m.db.Image()
	if err != nil {
		return nil, err
	}
	return newImage(content)
}

// incoming is the content of another server.
type incoming struct {
	*image
	machine *Machine
}

// Receive implements consensus.StateMachine.
func (m *Machine) Receive(r io.Reader) (consensus.Incoming, error) {
	content, err := engine.ReadImage(r)
	if err != nil {
		return nil, err
	}
	received, err := newImage(content)
	if err != nil {
		return nil, err
	}
	if received.position.Index == 0 {
		return nil, fmt.Errorf("%w: it has no position", engine.ErrInvalidImage)
	}
	return &incoming{image: received, machine: m}, nil
}

func (i *incoming) Members() consensus.Members { return i.members }

// Discard implements consensus.Incoming.
func (i *incoming) Discard() error { return nil }

// Install implements consensus.Incoming.
func (i *incoming) Install() error {
	i.machine.mu.Lock()
	defer i.machine.mu.Unlock()
	if err := i.machine.db.Replace(i.Image); err != nil {
		return err
	}
	if err := i.machine.load(); err != nil {
		return err
	}
	i.machine.listener.Replaced()
	return nil
}
