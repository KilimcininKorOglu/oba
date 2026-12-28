package raft

import (
	"bytes"
	"fmt"

	"github.com/KilimcininKorOglu/oba/internal/storage"
)

// serializeEntry encodes an entry to bytes. It fails when a DN, a name, a value
// or a count does not fit its field.
func serializeEntry(entry *storage.Entry) ([]byte, error) {
	var e encoder
	e.string16(entry.DN)
	e.count16(len(entry.Attributes))
	for name, values := range entry.Attributes {
		e.string16(name)
		e.count16(len(values))
		for _, value := range values {
			e.bytes32(value)
		}
	}
	data, err := e.result()
	if err != nil {
		return nil, fmt.Errorf("serialize entry %q: %w", entry.DN, err)
	}
	return data, nil
}

// deserializeEntry decodes an entry from bytes.
func deserializeEntry(data []byte) (*storage.Entry, error) {
	d := decoder{data: data}
	entry := storage.NewEntry(d.string16())
	for range d.uint16() {
		name := d.string16()
		values := make([][]byte, d.uint16())
		for i := range values {
			// An empty value stays an empty, non-nil slice.
			values[i] = append([]byte{}, d.take(int(d.uint32()))...)
		}
		entry.Attributes[name] = values
	}
	if err := d.err(); err != nil {
		return nil, err
	}
	return entry, nil
}

// entriesEqual reports whether two entries have the same DN and attributes.
func entriesEqual(a, b *storage.Entry) bool {
	if a == nil || b == nil {
		return a == b
	}
	if a.DN != b.DN || len(a.Attributes) != len(b.Attributes) {
		return false
	}
	for name, values := range a.Attributes {
		other, ok := b.Attributes[name]
		if !ok || !valuesEqual(values, other) {
			return false
		}
	}
	return true
}

func valuesEqual(a, b [][]byte) bool {
	if len(a) != len(b) {
		return false
	}
	for i := range a {
		if !bytes.Equal(a[i], b[i]) {
			return false
		}
	}
	return true
}

// CreatePutCommand creates a Raft command for a Put operation.
func CreatePutCommand(entry *storage.Entry) (*Command, error) {
	return CreatePutCommandForDB(entry, DBMain)
}

// CreatePutCommandForDB creates a Raft command for a Put operation on a specific database.
func CreatePutCommandForDB(entry *storage.Entry, dbID uint8) (*Command, error) {
	data, err := serializeEntry(entry)
	if err != nil {
		return nil, err
	}
	return &Command{
		Type:       CmdPut,
		DatabaseID: dbID,
		DN:         entry.DN,
		EntryDN:    entry.DN,
		EntryData:  data,
	}, nil
}

// CreateDeleteCommand creates a Raft command for a Delete operation.
func CreateDeleteCommand(dn string) *Command {
	return CreateDeleteCommandForDB(dn, DBMain)
}

// CreateDeleteCommandForDB creates a Raft command for a Delete operation on a specific database.
func CreateDeleteCommandForDB(dn string, dbID uint8) *Command {
	return &Command{
		Type:       CmdDelete,
		DatabaseID: dbID,
		DN:         dn,
	}
}

// CreateModifyDNCommand creates a Raft command for a ModifyDN operation.
func CreateModifyDNCommand(oldDN string, newEntry *storage.Entry) (*Command, error) {
	return CreateModifyDNCommandForDB(oldDN, newEntry, DBMain)
}

// CreateModifyDNCommandForDB creates a Raft command for a ModifyDN operation on a specific database.
func CreateModifyDNCommandForDB(oldDN string, newEntry *storage.Entry, dbID uint8) (*Command, error) {
	data, err := serializeEntry(newEntry)
	if err != nil {
		return nil, err
	}
	return &Command{
		Type:       CmdModifyDN,
		DatabaseID: dbID,
		DN:         newEntry.DN,
		OldDN:      oldDN,
		EntryDN:    newEntry.DN,
		EntryData:  data,
	}, nil
}
