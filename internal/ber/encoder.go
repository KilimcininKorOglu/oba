// Package ber implements ASN.1 BER (Basic Encoding Rules) encoding
// as specified in ITU-T X.690.
package ber

import (
	"bytes"
	"encoding/binary"
	"errors"
	"slices"
)

// Errors returned by the encoder
var (
	ErrInvalidTagClass  = errors.New("ber: invalid tag class")
	ErrInvalidTagNumber = errors.New("ber: invalid tag number")
	ErrNegativeLength   = errors.New("ber: negative length not allowed")
)

// BEREncoder encodes ASN.1 values using BER (Basic Encoding Rules).
type BEREncoder struct {
	buf []byte
}

// NewBEREncoder creates a new BER encoder with an optional initial capacity.
func NewBEREncoder(capacity int) *BEREncoder {
	if capacity <= 0 {
		capacity = 64
	}
	return &BEREncoder{
		buf: make([]byte, 0, capacity),
	}
}

// Bytes returns the encoded bytes.
func (e *BEREncoder) Bytes() []byte {
	return e.buf
}

// Reset clears the encoder buffer for reuse.
func (e *BEREncoder) Reset() {
	e.buf = e.buf[:0]
}

// Len returns the current length of encoded data.
func (e *BEREncoder) Len() int {
	return len(e.buf)
}

// WriteTag writes a BER tag byte(s) to the buffer.
// class: ClassUniversal, ClassApplication, ClassContextSpecific, or ClassPrivate
// constructed: TypePrimitive or TypeConstructed
// number: tag number (0-30 for short form, >30 for long form)
func (e *BEREncoder) WriteTag(class, constructed, number int) error {
	// Validate class
	if class != ClassUniversal && class != ClassApplication &&
		class != ClassContextSpecific && class != ClassPrivate {
		return ErrInvalidTagClass
	}

	// Validate tag number
	if number < 0 {
		return ErrInvalidTagNumber
	}

	e.appendTag(class|constructed, number)
	return nil
}

// appendTag writes a tag. The flags are the class and the constructed bit.
func (e *BEREncoder) appendTag(flags, number int) {
	// Short form: tag number fits in 5 bits (0-30)
	if number <= 30 {
		e.buf = append(e.buf, byte(flags|number)) // #nosec G115 -- the flags use the 3 bits above the number
		return
	}

	// Long form: all 5 bits set, then the tag number in base-128
	e.buf = append(e.buf, byte(flags|0x1F)) // #nosec G115 -- the flags use the 3 high bits of the byte
	e.writeBase128(number)
}

// writeBase128 encodes an integer in base-128 format (high bit indicates continuation)
func (e *BEREncoder) writeBase128(value int) {
	if value == 0 {
		e.buf = append(e.buf, 0)
		return
	}

	// Calculate how many bytes we need
	var bytes []byte
	for value > 0 {
		bytes = append(bytes, byte(value&0x7F))
		value >>= 7
	}

	// Write bytes in reverse order with continuation bits
	for i := len(bytes) - 1; i >= 0; i-- {
		b := bytes[i]
		if i > 0 {
			b |= 0x80 // Set continuation bit for all but last byte
		}
		e.buf = append(e.buf, b)
	}
}

// WriteLength writes a BER length value to the buffer.
// Uses short form for lengths 0-127, long form for larger values.
func (e *BEREncoder) WriteLength(length int) error {
	if length < 0 {
		return ErrNegativeLength
	}
	e.buf = appendLength(e.buf, length)
	return nil
}

// appendLength appends the shortest form of a length that is not negative.
func appendLength(dst []byte, length int) []byte {
	// Short form: length fits in 7 bits (0-127)
	if length <= MaxShortFormLength {
		return append(dst, byte(length)) // #nosec G115 -- at most 127
	}

	// Long form: the number of length bytes, then the length in big-endian order
	var octets [8]byte
	binary.BigEndian.PutUint64(octets[:], uint64(length)) // #nosec G115 -- the callers refuse negative lengths
	value := bytes.TrimLeft(octets[:], "\x00")
	dst = append(dst, LengthLongFormBit|byte(len(value))) // #nosec G115 -- at most 8 bytes
	return append(dst, value...)
}

// WriteBoolean writes a BER-encoded boolean value.
// Per X.690, FALSE is encoded as 0x00, TRUE as any non-zero value (we use 0xFF).
func (e *BEREncoder) WriteBoolean(v bool) error {
	if err := e.WriteTag(ClassUniversal, TypePrimitive, TagBoolean); err != nil {
		return err
	}
	if err := e.WriteLength(1); err != nil {
		return err
	}
	if v {
		e.buf = append(e.buf, 0xFF)
	} else {
		e.buf = append(e.buf, 0x00)
	}
	return nil
}

// WriteInteger writes a BER-encoded integer value.
// Uses the minimum number of octets with two's complement representation.
func (e *BEREncoder) WriteInteger(v int64) error {
	if err := e.WriteTag(ClassUniversal, TypePrimitive, TagInteger); err != nil {
		return err
	}

	// Encode the integer value
	encoded := encodeInteger(v)

	if err := e.WriteLength(len(encoded)); err != nil {
		return err
	}
	e.buf = append(e.buf, encoded...)
	return nil
}

// encodeInteger encodes an int64 as a minimal two's complement byte slice.
func encodeInteger(v int64) []byte {
	octets := make([]byte, 8)
	binary.BigEndian.PutUint64(octets, uint64(v)) // #nosec G115 -- keeps the two's complement bits

	// A first byte that only repeats the sign bit of the second one is not needed.
	for len(octets) > 1 && (octets[0] == 0x00 && octets[1] < 0x80 || octets[0] == 0xFF && octets[1] >= 0x80) {
		octets = octets[1:]
	}
	return octets
}

// WriteOctetString writes a BER-encoded octet string.
func (e *BEREncoder) WriteOctetString(v []byte) error {
	if err := e.WriteTag(ClassUniversal, TypePrimitive, TagOctetString); err != nil {
		return err
	}
	if err := e.WriteLength(len(v)); err != nil {
		return err
	}
	e.buf = append(e.buf, v...)
	return nil
}

// WriteEnumerated writes a BER-encoded enumerated value.
// Enumerated values are encoded identically to integers.
func (e *BEREncoder) WriteEnumerated(v int64) error {
	if err := e.WriteTag(ClassUniversal, TypePrimitive, TagEnumerated); err != nil {
		return err
	}

	encoded := encodeInteger(v)

	if err := e.WriteLength(len(encoded)); err != nil {
		return err
	}
	e.buf = append(e.buf, encoded...)
	return nil
}

// WriteNull writes a BER-encoded null value.
func (e *BEREncoder) WriteNull() error {
	if err := e.WriteTag(ClassUniversal, TypePrimitive, TagNull); err != nil {
		return err
	}
	return e.WriteLength(0)
}

// WriteRaw writes raw bytes directly to the buffer.
// Useful for pre-encoded data or custom encoding.
func (e *BEREncoder) WriteRaw(data []byte) {
	e.buf = append(e.buf, data...)
}

// WriteTaggedValue writes a context-specific tagged value.
// This is commonly used in LDAP for protocol-specific fields.
func (e *BEREncoder) WriteTaggedValue(tagNumber int, constructed bool, value []byte) error {
	constructedFlag := TypePrimitive
	if constructed {
		constructedFlag = TypeConstructed
	}

	if err := e.WriteTag(ClassContextSpecific, constructedFlag, tagNumber); err != nil {
		return err
	}
	if err := e.WriteLength(len(value)); err != nil {
		return err
	}
	e.buf = append(e.buf, value...)
	return nil
}

// BeginSequence starts a SEQUENCE and returns the position for length fixup.
// The caller must call EndSequence with the returned position after writing
// all sequence contents.
func (e *BEREncoder) BeginSequence() int {
	// Write SEQUENCE tag (Universal, Constructed, 0x10)
	e.buf = append(e.buf, byte(ClassUniversal|TypeConstructed|TagSequence))
	// Reserve space for length - we'll use a placeholder
	// Return the position where length should be written
	pos := len(e.buf)
	// Reserve 4 bytes for length (allows up to 16MB content)
	// Format: 0x83 followed by 3 bytes of length
	e.buf = append(e.buf, 0x00, 0x00, 0x00, 0x00)
	return pos
}

// EndSequence fixes up the length at the position returned by BeginSequence.
// It calculates the actual content length and writes it in the reserved space.
func (e *BEREncoder) EndSequence(pos int) error {
	return e.fixupLength(pos)
}

// BeginSet starts a SET and returns the position for length fixup.
// The caller must call EndSet with the returned position after writing
// all set contents.
func (e *BEREncoder) BeginSet() int {
	// Write SET tag (Universal, Constructed, 0x11)
	e.buf = append(e.buf, byte(ClassUniversal|TypeConstructed|TagSet))
	// Reserve space for length
	pos := len(e.buf)
	// Reserve 4 bytes for length
	e.buf = append(e.buf, 0x00, 0x00, 0x00, 0x00)
	return pos
}

// EndSet fixes up the length at the position returned by BeginSet.
func (e *BEREncoder) EndSet(pos int) error {
	return e.fixupLength(pos)
}

// WriteContextTag writes a context-specific tag and returns the position for length fixup.
// This is used for LDAP protocol fields with implicit or explicit tagging.
// The caller must call EndContextTag with the returned position after writing the content.
func (e *BEREncoder) WriteContextTag(num int, constructed bool) int {
	constructedFlag := TypePrimitive
	if constructed {
		constructedFlag = TypeConstructed
	}

	e.appendTag(ClassContextSpecific|constructedFlag, num)

	// Reserve space for length
	pos := len(e.buf)
	e.buf = append(e.buf, 0x00, 0x00, 0x00, 0x00)
	return pos
}

// EndContextTag fixes up the length at the position returned by WriteContextTag.
func (e *BEREncoder) EndContextTag(pos int) error {
	return e.fixupLength(pos)
}

// WriteApplicationTag writes an application-specific tag and returns the position for length fixup.
// This is used for LDAP message types (e.g., BindRequest, SearchRequest).
func (e *BEREncoder) WriteApplicationTag(num int, constructed bool) int {
	constructedFlag := TypePrimitive
	if constructed {
		constructedFlag = TypeConstructed
	}

	e.appendTag(ClassApplication|constructedFlag, num)

	// Reserve space for length
	pos := len(e.buf)
	e.buf = append(e.buf, 0x00, 0x00, 0x00, 0x00)
	return pos
}

// EndApplicationTag fixes up the length at the position returned by WriteApplicationTag.
func (e *BEREncoder) EndApplicationTag(pos int) error {
	return e.fixupLength(pos)
}

// fixupLength calculates the actual content length and writes it at the reserved position.
// It uses the most compact length encoding possible.
func (e *BEREncoder) fixupLength(pos int) error {
	// Calculate content length (everything after the 4 reserved bytes)
	contentLength := len(e.buf) - pos - 4

	if contentLength < 0 {
		return ErrNegativeLength
	}

	// The content moves when the length does not need exactly the reserved bytes.
	var length [9]byte
	e.buf = slices.Replace(e.buf, pos, pos+4, appendLength(length[:0], contentLength)...)
	return nil
}
