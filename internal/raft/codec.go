package raft

import (
	"bytes"
	"encoding/binary"
	"fmt"
	"math"
)

// encoder builds the little-endian wire format of commands and entries. The
// first value that does not fit its field sets err, and the output is then
// unusable. A silent cut would make every node fail when it applies the
// command.
type encoder struct {
	buf []byte
	err error
}

// result returns the encoded bytes.
func (e *encoder) result() ([]byte, error) {
	if e.err != nil {
		return nil, e.err
	}
	return e.buf, nil
}

func (e *encoder) fail(value, limit int) {
	if e.err == nil {
		e.err = fmt.Errorf("%w: %d, limit %d", ErrFieldTooLarge, value, limit)
	}
}

func (e *encoder) byte(v uint8) {
	e.buf = append(e.buf, v)
}

func (e *encoder) bool(v bool) {
	if v {
		e.byte(1)
		return
	}
	e.byte(0)
}

func (e *encoder) uint64(v uint64) {
	e.buf = binary.LittleEndian.AppendUint64(e.buf, v)
}

// count16 writes a length or count as 16 bits.
func (e *encoder) count16(n int) {
	if n < 0 || n > math.MaxUint16 {
		e.fail(n, math.MaxUint16)
		return
	}
	e.buf = binary.LittleEndian.AppendUint16(e.buf, uint16(n))
}

// count32 writes a length or count as 32 bits.
func (e *encoder) count32(n int) {
	if n < 0 || n > math.MaxUint32 {
		e.fail(n, math.MaxUint32)
		return
	}
	e.buf = binary.LittleEndian.AppendUint32(e.buf, uint32(n))
}

// index32 writes an index as signed 32 bits.
func (e *encoder) index32(n int) {
	if n < math.MinInt32 || n > math.MaxInt32 {
		e.fail(n, math.MaxInt32)
		return
	}
	e.buf = binary.LittleEndian.AppendUint32(e.buf, uint32(int32(n))) // #nosec G115 -- keeps the bits of a negative index
}

// string16 writes a string with a 16-bit length.
func (e *encoder) string16(s string) {
	e.count16(len(s))
	e.buf = append(e.buf, s...)
}

// strings16 writes a list of strings with a 16-bit count.
func (e *encoder) strings16(list []string) {
	e.count16(len(list))
	for _, s := range list {
		e.string16(s)
	}
}

// bytes32 writes bytes with a 32-bit length.
func (e *encoder) bytes32(data []byte) {
	e.count32(len(data))
	e.buf = append(e.buf, data...)
}

// decoder reads the format of encoder. After the first read beyond the end
// every further read returns the zero value and err reports the corruption.
type decoder struct {
	data   []byte
	failed bool
}

func (d *decoder) err() error {
	if d.failed {
		return ErrLogCorrupted
	}
	return nil
}

// more reports whether unread bytes are left.
func (d *decoder) more() bool {
	return !d.failed && len(d.data) > 0
}

// take returns the next n bytes. They share the memory of the input.
func (d *decoder) take(n int) []byte {
	if d.failed || n > len(d.data) {
		d.failed = true
		return nil
	}
	part := d.data[:n]
	d.data = d.data[n:]
	return part
}

func (d *decoder) byte() uint8 {
	if part := d.take(1); part != nil {
		return part[0]
	}
	return 0
}

func (d *decoder) bool() bool {
	return d.byte() != 0
}

func (d *decoder) uint16() uint16 {
	if part := d.take(2); part != nil {
		return binary.LittleEndian.Uint16(part)
	}
	return 0
}

func (d *decoder) uint32() uint32 {
	if part := d.take(4); part != nil {
		return binary.LittleEndian.Uint32(part)
	}
	return 0
}

func (d *decoder) uint64() uint64 {
	if part := d.take(8); part != nil {
		return binary.LittleEndian.Uint64(part)
	}
	return 0
}

func (d *decoder) index32() int {
	return int(int32(d.uint32())) // #nosec G115 -- restores the sign that index32 of encoder wrote
}

func (d *decoder) string16() string {
	return string(d.take(int(d.uint16())))
}

func (d *decoder) strings16() []string {
	list := make([]string, d.uint16())
	for i := range list {
		list[i] = d.string16()
	}
	return list
}

// bytes32 returns a copy, or nil for an empty value.
func (d *decoder) bytes32() []byte {
	part := d.take(int(d.uint32()))
	if len(part) == 0 {
		return nil
	}
	return bytes.Clone(part)
}
