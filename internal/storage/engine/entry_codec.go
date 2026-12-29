package engine

import (
	"bytes"
	"encoding/binary"
	"errors"
	"fmt"
	"math"

	"github.com/KilimcininKorOglu/oba/internal/schema"
	"github.com/KilimcininKorOglu/oba/internal/storage"
)

// ErrEntryTooLarge is returned for an entry that the storage format cannot hold.
var ErrEntryTooLarge = errors.New("entry too large")

const (
	// MaxDNSize is the maximum length of a DN and of its key in bytes. An index
	// stores the key next to each value, and both must fit half a page.
	MaxDNSize = 1024

	// MaxEntrySize is the maximum size of a stored entry in bytes. One
	// transaction can hold several of them.
	MaxEntrySize = 64 * 1024 * 1024
)

// EntrySize returns the size of an entry before encryption, or ErrEntryTooLarge
// when no database can store it.
func EntrySize(entry *storage.Entry) (int, error) {
	if len(entry.DN) > MaxDNSize {
		return 0, fmt.Errorf("%w: a DN of %d bytes, limit %d", ErrEntryTooLarge, len(entry.DN), MaxDNSize)
	}
	size := 4 + len(entry.DN) + 4
	for name, values := range entry.Attributes {
		if len(name) > math.MaxUint16 {
			return 0, fmt.Errorf("%w: attribute name of %d bytes", ErrEntryTooLarge, len(name))
		}
		size += 2 + len(name) + 4
		for _, v := range values {
			size += 4 + len(v)
		}
	}
	if size > MaxEntrySize {
		return 0, fmt.Errorf("%w: %d bytes, limit %d", ErrEntryTooLarge, size, MaxEntrySize)
	}
	return size, nil
}

// serializeEntry encodes an entry as its DN and its attributes. An attribute
// name has a 2-byte length, everything else a 4-byte length.
func serializeEntry(entry *storage.Entry) ([]byte, error) {
	if entry == nil {
		return nil, ErrInvalidEntry
	}
	// The limits also prove that every length and count below fits its field.
	size, err := EntrySize(entry)
	if err != nil {
		return nil, err
	}

	buf := make([]byte, 0, size)
	buf = appendCount(buf, len(entry.DN))
	buf = append(buf, entry.DN...)
	buf = appendCount(buf, len(entry.Attributes))
	for name, values := range entry.Attributes {
		buf = binary.LittleEndian.AppendUint16(buf, uint16(len(name))) // #nosec G115 -- checked above
		buf = append(buf, name...)
		buf = appendCount(buf, len(values))
		for _, v := range values {
			buf = appendCount(buf, len(v))
			buf = append(buf, v...)
		}
	}
	return buf, nil
}

func appendCount(buf []byte, n int) []byte {
	return binary.LittleEndian.AppendUint32(buf, uint32(n)) // #nosec G115 -- serializeEntry limits the total size
}

// deserializeEntry decodes the entry with the key. It returns ErrInvalidEntry
// for damaged data.
func deserializeEntry(key string, data []byte) (*storage.Entry, error) {
	r := &entryReader{data: data}
	dn := string(r.take(r.count32()))

	attributes := make(map[string][][]byte)
	for range r.count32() {
		name := string(r.take(r.count16()))
		values := r.values()
		if r.failed {
			break
		}
		attributes[name] = values
	}
	if r.failed {
		return nil, fmt.Errorf("%w: damaged data of %s", ErrInvalidEntry, key)
	}
	return &storage.Entry{DN: dn, Key: schema.Key(key), Attributes: attributes}, nil
}

// entryReader reads the fields of an encoded entry. After a field that is not
// complete, failed is set and all reads return zero values.
type entryReader struct {
	data   []byte
	failed bool
}

func (r *entryReader) take(n int) []byte {
	if r.failed || n > len(r.data) {
		r.failed = true
		return nil
	}
	field := r.data[:n]
	r.data = r.data[n:]
	return field
}

func (r *entryReader) count16() int {
	if field := r.take(2); field != nil {
		return int(binary.LittleEndian.Uint16(field))
	}
	return 0
}

func (r *entryReader) count32() int {
	if field := r.take(4); field != nil {
		return int(binary.LittleEndian.Uint32(field))
	}
	return 0
}

func (r *entryReader) values() [][]byte {
	count := r.count32()
	// Each value needs 4 bytes, so damaged data cannot ask for much memory.
	values := make([][]byte, 0, min(count, len(r.data)/4))
	for range count {
		value := r.take(r.count32())
		if r.failed {
			return nil
		}
		values = append(values, bytes.Clone(value))
	}
	return values
}
