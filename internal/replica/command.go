package replica

import (
	"errors"
	"fmt"
	"maps"
	"slices"

	"github.com/KilimcininKorOglu/oba/internal/schema"
	"github.com/KilimcininKorOglu/oba/internal/storage"
	"github.com/KilimcininKorOglu/oba/internal/wire"
)

// ErrUnknownCommand means that this version cannot read a command. A server that
// went on would differ from the others, so it stops.
var ErrUnknownCommand = errors.New("replica: unknown command")

// RequestID names a request. A command that is sent again with the same ID has
// no second effect.
type RequestID [16]byte

// Command is one write.
type Command struct {
	ID        RequestID
	Operation Operation
}

// Operation is what a command does.
type Operation interface {
	kind() byte
	encode(w *wire.Writer)
	apply(c *change) error
}

// Add stores a new entry.
type Add struct {
	Entry *storage.Entry

	// Top marks the first entry of the directory. It needs no parent.
	Top bool
}

// Modify replaces the attributes of an entry with those of Entry.
type Modify struct {
	Entry *storage.Entry
}

// Delete removes an entry without children.
type Delete struct {
	DN string
}

// Move gives an entry the DN and the attributes of Entry. The entries below it
// move with it.
type Move struct {
	DN    string
	Entry *storage.Entry
}

// Set stores a value under a name, such as the settings or the access rules. A
// nil value removes it.
type Set struct {
	Name  string
	Value []byte
}

// SetLogin stores the state of the failed logins of an entry. It moves and goes
// with the entry. An empty state removes it.
type SetLogin struct {
	Key   schema.Key
	State []byte
}

// The kinds are part of the stored log, so a kind never changes its number.
const (
	kindAdd byte = iota + 1
	kindModify
	kindDelete
	kindMove
	kindSet
	kindSetLogin
	kindBatch
	kindAnswered
)

// MaxReplySize is the size of all stored replies together, and so also the limit
// of one.
const MaxReplySize = 16 << 20

// Answered does an operation and keeps a reply for the sender next to its result.
// Only a whole command can have a reply.
type Answered struct {
	Operation Operation
	Reply     []byte
}

func (Answered) kind() byte { return kindAnswered }

func (o Answered) encode(w *wire.Writer) {
	w.Bytes(o.Reply)
	w.Byte(o.Operation.kind())
	o.Operation.encode(w)
}

func readAnswered(r *wire.Reader) Operation {
	reply, kind := r.Bytes(), r.Byte()
	if kind == kindAnswered {
		return nil
	}
	if operation := readOperation(kind, r); operation != nil {
		return Answered{Operation: operation, Reply: reply}
	}
	return nil
}

// Batch does several operations in their order, or none of them. It holds no
// other Batch.
type Batch []Operation

func (Batch) kind() byte { return kindBatch }

func (o Batch) encode(w *wire.Writer) {
	w.Count(len(o))
	for _, operation := range o {
		w.Byte(operation.kind())
		operation.encode(w)
	}
}

func readBatch(r *wire.Reader) Operation {
	batch := Batch{}
	for range r.Count() {
		read, known := readers[r.Byte()]
		if !known {
			return nil
		}
		batch = append(batch, read(r))
	}
	return batch
}

// readOperation returns nil for an operation that this version does not know.
func readOperation(kind byte, r *wire.Reader) Operation {
	switch kind {
	case kindBatch:
		return readBatch(r)
	case kindAnswered:
		return readAnswered(r)
	}
	if read, known := readers[kind]; known {
		return read(r)
	}
	return nil
}

func (Add) kind() byte      { return kindAdd }
func (Modify) kind() byte   { return kindModify }
func (Delete) kind() byte   { return kindDelete }
func (Move) kind() byte     { return kindMove }
func (Set) kind() byte      { return kindSet }
func (SetLogin) kind() byte { return kindSetLogin }

func (o Add) encode(w *wire.Writer) {
	w.Bool(o.Top)
	writeEntry(w, o.Entry)
}

func (o Modify) encode(w *wire.Writer) { writeEntry(w, o.Entry) }
func (o Delete) encode(w *wire.Writer) { w.String(o.DN) }

func (o Move) encode(w *wire.Writer) {
	w.String(o.DN)
	writeEntry(w, o.Entry)
}

func (o Set) encode(w *wire.Writer) {
	w.String(o.Name)
	w.Bool(o.Value != nil)
	w.Bytes(o.Value)
}

func (o SetLogin) encode(w *wire.Writer) {
	w.String(string(o.Key))
	w.Bytes(o.State)
}

// readers reads the operation of each kind.
var readers = map[byte]func(r *wire.Reader) Operation{
	kindAdd:    func(r *wire.Reader) Operation { return Add{Top: r.Bool(), Entry: readEntry(r)} },
	kindModify: func(r *wire.Reader) Operation { return Modify{Entry: readEntry(r)} },
	kindDelete: func(r *wire.Reader) Operation { return Delete{DN: r.String()} },
	kindMove:   func(r *wire.Reader) Operation { return Move{DN: r.String(), Entry: readEntry(r)} },
	kindSet: func(r *wire.Reader) Operation {
		name, exists, value := r.String(), r.Bool(), r.Bytes()
		if exists && value == nil {
			value = []byte{}
		}
		return Set{Name: name, Value: value}
	},
	kindSetLogin: func(r *wire.Reader) Operation {
		return SetLogin{Key: schema.Key(r.String()), State: r.Bytes()}
	},
}

// Encode returns the command as it stands in the log.
func (c Command) Encode() []byte {
	w := &wire.Writer{}
	w.Byte(c.Operation.kind())
	w.Bytes(c.ID[:])
	c.Operation.encode(w)
	return w.Data()
}

// DecodeCommand reads what Encode wrote.
func DecodeCommand(data []byte) (Command, error) {
	r := wire.NewReader(data)
	kind := r.Byte()
	id := r.Bytes()
	command := Command{Operation: readOperation(kind, r)}
	if command.Operation == nil {
		return Command{}, fmt.Errorf("%w: kind %d", ErrUnknownCommand, kind)
	}
	if err := r.Done(); err != nil {
		return Command{}, fmt.Errorf("%w: %w", ErrUnknownCommand, err)
	}
	if copy(command.ID[:], id) != len(command.ID) || len(id) != len(command.ID) {
		return Command{}, fmt.Errorf("%w: a request ID of %d bytes", ErrUnknownCommand, len(id))
	}
	return command, nil
}

func writeEntry(w *wire.Writer, entry *storage.Entry) {
	w.String(entry.DN)
	w.Count(len(entry.Attributes))
	for _, name := range slices.Sorted(maps.Keys(entry.Attributes)) {
		w.String(name)
		w.Count(len(entry.Attributes[name]))
		for _, value := range entry.Attributes[name] {
			w.Bytes(value)
		}
	}
}

func readEntry(r *wire.Reader) *storage.Entry {
	entry := storage.NewEntry(r.String())
	for range r.Count() {
		name := r.String()
		values := make([][]byte, r.Count())
		for i := range values {
			values[i] = r.Bytes()
		}
		entry.Attributes[name] = values
	}
	return entry
}
