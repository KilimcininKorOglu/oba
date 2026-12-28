// Package wire encodes values for the replicated log and for the messages
// between servers. Lengths have a variable size, so no value is too large for
// its field.
package wire

import (
	"bytes"
	"encoding/binary"
	"errors"
)

// ErrMalformed means that the data is not what a Writer wrote.
var ErrMalformed = errors.New("wire: malformed data")

// Writer appends values to a buffer. The zero value is ready to use.
type Writer struct {
	buf []byte
}

// Data returns the encoded values.
func (w *Writer) Data() []byte { return w.buf }

// Byte writes one byte.
func (w *Writer) Byte(v byte) { w.buf = append(w.buf, v) }

// Bool writes a truth value.
func (w *Writer) Bool(v bool) {
	if v {
		w.Byte(1)
		return
	}
	w.Byte(0)
}

// Uint writes a number.
func (w *Writer) Uint(v uint64) { w.buf = binary.AppendUvarint(w.buf, v) }

// Count writes the length of a list. The caller writes the items after it.
func (w *Writer) Count(n int) {
	w.Uint(uint64(n)) // #nosec G115 -- a length is never negative
}

// Bytes writes a byte sequence.
func (w *Writer) Bytes(v []byte) {
	w.Count(len(v))
	w.buf = append(w.buf, v...)
}

// String writes a string.
func (w *Writer) String(v string) {
	w.Count(len(v))
	w.buf = append(w.buf, v...)
}

// Reader reads what a Writer wrote. After the first error all methods return
// zero values. Call Done at the end.
type Reader struct {
	data   []byte
	failed bool
}

// NewReader returns a reader of data.
func NewReader(data []byte) *Reader { return &Reader{data: data} }

// Done returns ErrMalformed when a value was missing or when data is left.
func (r *Reader) Done() error {
	if r.failed || len(r.data) > 0 {
		return ErrMalformed
	}
	return nil
}

// Byte reads one byte.
func (r *Reader) Byte() byte {
	if part := r.take(1); part != nil {
		return part[0]
	}
	return 0
}

// Bool reads a truth value.
func (r *Reader) Bool() bool {
	v := r.Byte()
	r.failed = r.failed || v > 1
	return v == 1
}

// Uint reads a number.
func (r *Reader) Uint() uint64 {
	if r.failed {
		return 0
	}
	v, size := binary.Uvarint(r.data)
	if size <= 0 {
		r.failed = true
		return 0
	}
	r.data = r.data[size:]
	return v
}

// Count reads the length of a list. It is never larger than the rest of the
// data, so the caller can allocate the list.
func (r *Reader) Count() int {
	n := r.Uint()
	if n > uint64(len(r.data)) {
		r.failed = true
		return 0
	}
	return int(n) // #nosec G115 -- at most the length of a slice
}

// Bytes reads a byte sequence. The result is a copy, and nil when it is empty.
func (r *Reader) Bytes() []byte {
	part := r.take(r.Count())
	if len(part) == 0 {
		return nil
	}
	return bytes.Clone(part)
}

// String reads a string.
func (r *Reader) String() string { return string(r.take(r.Count())) }

func (r *Reader) take(n int) []byte {
	if r.failed || n > len(r.data) {
		r.failed = true
		return nil
	}
	part := r.data[:n]
	r.data = r.data[n:]
	return part
}
