// Package bertest builds BER messages for tests.
package bertest

import "github.com/KilimcininKorOglu/oba/internal/ber"

// Encoder is a BER encoder that panics on the first error, so a test never
// sends a message that is not complete.
type Encoder struct {
	*ber.BEREncoder
}

// NewEncoder returns an empty encoder with the given initial capacity.
func NewEncoder(capacity int) *Encoder {
	return &Encoder{ber.NewBEREncoder(capacity)}
}

func must(err error) {
	if err != nil {
		panic(err)
	}
}

// WriteBoolean writes a BOOLEAN.
func (e *Encoder) WriteBoolean(v bool) { must(e.BEREncoder.WriteBoolean(v)) }

// WriteInteger writes an INTEGER.
func (e *Encoder) WriteInteger(v int64) { must(e.BEREncoder.WriteInteger(v)) }

// WriteEnumerated writes an ENUMERATED.
func (e *Encoder) WriteEnumerated(v int64) { must(e.BEREncoder.WriteEnumerated(v)) }

// WriteNull writes a NULL.
func (e *Encoder) WriteNull() { must(e.BEREncoder.WriteNull()) }

// WriteOctetString writes an OCTET STRING.
func (e *Encoder) WriteOctetString(v []byte) { must(e.BEREncoder.WriteOctetString(v)) }

// WriteTaggedValue writes a context-specific value.
func (e *Encoder) WriteTaggedValue(tag int, constructed bool, value []byte) {
	must(e.BEREncoder.WriteTaggedValue(tag, constructed, value))
}

// EndSequence ends the SEQUENCE that BeginSequence started at pos.
func (e *Encoder) EndSequence(pos int) { must(e.BEREncoder.EndSequence(pos)) }

// EndSet ends the SET that BeginSet started at pos.
func (e *Encoder) EndSet(pos int) { must(e.BEREncoder.EndSet(pos)) }

// EndContextTag ends the value that WriteContextTag started at pos.
func (e *Encoder) EndContextTag(pos int) { must(e.BEREncoder.EndContextTag(pos)) }

// EndApplicationTag ends the value that WriteApplicationTag started at pos.
func (e *Encoder) EndApplicationTag(pos int) { must(e.BEREncoder.EndApplicationTag(pos)) }
