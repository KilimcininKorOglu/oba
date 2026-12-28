package ber

import (
	"bytes"
	"testing"

	"github.com/KilimcininKorOglu/oba/internal/testutil"
)

// checkBytes compares the output of the encoder with the bytes of X.690.
func checkBytes(t *testing.T, enc *BEREncoder, want ...byte) {
	t.Helper()
	if !bytes.Equal(enc.Bytes(), want) {
		t.Errorf("encoded bytes = % X, want % X", enc.Bytes(), want)
	}
}

func checkInteger(t *testing.T, dec *BERDecoder, want int64) {
	t.Helper()
	testutil.Equal(t, "integer", testutil.Must(dec.ReadInteger())(t), want)
}

func checkString(t *testing.T, dec *BERDecoder, want string) {
	t.Helper()
	testutil.Equal(t, "octet string", string(testutil.Must(dec.ReadOctetString())(t)), want)
}

// checkTag compares the next tag and proves that the decoder does not move.
func checkTag(t *testing.T, dec *BERDecoder, wantClass, wantConstructed, wantNumber int) {
	t.Helper()
	offset := dec.Offset()
	class, constructed, number, err := dec.PeekTag()
	testutil.NoError(t, err)
	testutil.Equal(t, "class", class, wantClass)
	testutil.Equal(t, "constructed", constructed, wantConstructed)
	testutil.Equal(t, "tag number", number, wantNumber)
	testutil.Equal(t, "offset after PeekTag", dec.Offset(), offset)
}

// TestSequenceEncodeDecode tests basic SEQUENCE encoding and decoding
func TestSequenceEncodeDecode(t *testing.T) {
	t.Run("empty sequence", func(t *testing.T) {
		enc := NewBEREncoder(64)
		testutil.NoError(t, enc.EndSequence(enc.BeginSequence()))
		checkBytes(t, enc, 0x30, 0x00)

		length := testutil.Must(NewBERDecoder(enc.Bytes()).ExpectSequence())(t)
		testutil.Equal(t, "length", length, 0)
	})

	t.Run("sequence with integer", func(t *testing.T) {
		enc := NewBEREncoder(64)
		pos := enc.BeginSequence()
		testutil.NoError(t, enc.WriteInteger(42))
		testutil.NoError(t, enc.EndSequence(pos))
		checkBytes(t, enc, 0x30, 0x03, 0x02, 0x01, 0x2A)

		dec := NewBERDecoder(enc.Bytes())
		testutil.Equal(t, "length", testutil.Must(dec.ExpectSequence())(t), 3)
		checkInteger(t, dec, 42)
	})

	t.Run("sequence with multiple elements", func(t *testing.T) {
		enc := NewBEREncoder(64)
		pos := enc.BeginSequence()
		testutil.NoError(t, enc.WriteInteger(1))
		testutil.NoError(t, enc.WriteOctetString([]byte("hello")))
		testutil.NoError(t, enc.WriteBoolean(true))
		testutil.NoError(t, enc.EndSequence(pos))

		dec := NewBERDecoder(enc.Bytes())
		// The integer has 3 bytes, the string 7 and the boolean 3.
		testutil.Equal(t, "length", testutil.Must(dec.ExpectSequence())(t), 13)
		checkInteger(t, dec, 1)
		checkString(t, dec, "hello")
		testutil.Equal(t, "boolean", testutil.Must(dec.ReadBoolean())(t), true)
	})
}

// TestSetEncodeDecode tests basic SET encoding and decoding
func TestSetEncodeDecode(t *testing.T) {
	t.Run("empty set", func(t *testing.T) {
		enc := NewBEREncoder(64)
		testutil.NoError(t, enc.EndSet(enc.BeginSet()))
		checkBytes(t, enc, 0x31, 0x00)

		length := testutil.Must(NewBERDecoder(enc.Bytes()).ExpectSet())(t)
		testutil.Equal(t, "length", length, 0)
	})

	t.Run("set with elements", func(t *testing.T) {
		enc := NewBEREncoder(64)
		pos := enc.BeginSet()
		testutil.NoError(t, enc.WriteInteger(100))
		testutil.NoError(t, enc.WriteOctetString([]byte("test")))
		testutil.NoError(t, enc.EndSet(pos))

		dec := NewBERDecoder(enc.Bytes())
		testutil.Equal(t, "length", testutil.Must(dec.ExpectSet())(t), 9)
		checkInteger(t, dec, 100)
		checkString(t, dec, "test")
	})
}

// TestNestedSequences tests deeply nested SEQUENCE structures
func TestNestedSequences(t *testing.T) {
	t.Run("two level nesting", func(t *testing.T) {
		enc := NewBEREncoder(128)
		outer := enc.BeginSequence()
		inner := enc.BeginSequence()
		testutil.NoError(t, enc.WriteInteger(123))
		testutil.NoError(t, enc.EndSequence(inner))
		testutil.NoError(t, enc.WriteOctetString([]byte("outer")))
		testutil.NoError(t, enc.EndSequence(outer))

		dec := NewBERDecoder(enc.Bytes())
		testutil.Equal(t, "outer length", testutil.Must(dec.ExpectSequence())(t), 12)
		testutil.Equal(t, "inner length", testutil.Must(dec.ExpectSequence())(t), 3)
		checkInteger(t, dec, 123)
		checkString(t, dec, "outer")
	})

	t.Run("three level nesting", func(t *testing.T) {
		enc := NewBEREncoder(256)
		first := enc.BeginSequence()
		second := enc.BeginSequence()
		third := enc.BeginSequence()
		testutil.NoError(t, enc.WriteInteger(999))
		testutil.NoError(t, enc.EndSequence(third))
		testutil.NoError(t, enc.EndSequence(second))
		testutil.NoError(t, enc.EndSequence(first))

		dec := NewBERDecoder(enc.Bytes())
		for range 3 {
			dec = testutil.Must(dec.ReadSequenceContents())(t)
		}
		checkInteger(t, dec, 999)
	})
}

// TestContextSpecificTags tests context-specific tag encoding and decoding
func TestContextSpecificTags(t *testing.T) {
	t.Run("primitive context tag 0", func(t *testing.T) {
		enc := NewBEREncoder(64)
		pos := enc.WriteContextTag(0, false)
		enc.WriteRaw([]byte{0x01, 0x02, 0x03})
		testutil.NoError(t, enc.EndContextTag(pos))
		checkBytes(t, enc, 0x80, 0x03, 0x01, 0x02, 0x03)

		length := testutil.Must(NewBERDecoder(enc.Bytes()).ExpectContextTag(0))(t)
		testutil.Equal(t, "length", length, 3)
	})

	t.Run("constructed context tag 1", func(t *testing.T) {
		enc := NewBEREncoder(64)
		pos := enc.WriteContextTag(1, true)
		testutil.NoError(t, enc.WriteInteger(42))
		testutil.NoError(t, enc.EndContextTag(pos))
		checkBytes(t, enc, 0xA1, 0x03, 0x02, 0x01, 0x2A)

		dec := NewBERDecoder(enc.Bytes())
		testutil.Equal(t, "length", testutil.Must(dec.ExpectContextTag(1))(t), 3)
		checkInteger(t, dec, 42)
	})

	t.Run("context tag with high number", func(t *testing.T) {
		enc := NewBEREncoder(64)
		pos := enc.WriteContextTag(31, false) // Long form tag
		enc.WriteRaw([]byte{0xFF})
		testutil.NoError(t, enc.EndContextTag(pos))
		checkBytes(t, enc, 0x9F, 0x1F, 0x01, 0xFF)

		length := testutil.Must(NewBERDecoder(enc.Bytes()).ExpectContextTag(31))(t)
		testutil.Equal(t, "length", length, 1)
	})

	t.Run("IsContextTag helper", func(t *testing.T) {
		enc := NewBEREncoder(64)
		pos := enc.WriteContextTag(5, true)
		testutil.NoError(t, enc.WriteNull())
		testutil.NoError(t, enc.EndContextTag(pos))

		dec := NewBERDecoder(enc.Bytes())
		testutil.Equal(t, "IsContextTag(5)", dec.IsContextTag(5), true)
		testutil.Equal(t, "IsContextTag(4)", dec.IsContextTag(4), false)
		testutil.Equal(t, "IsContextTag(6)", dec.IsContextTag(6), false)
	})

	t.Run("ReadContextTagContents", func(t *testing.T) {
		enc := NewBEREncoder(64)
		pos := enc.WriteContextTag(3, true)
		testutil.NoError(t, enc.WriteInteger(777))
		testutil.NoError(t, enc.WriteOctetString([]byte("ctx")))
		testutil.NoError(t, enc.EndContextTag(pos))

		sub := testutil.Must(NewBERDecoder(enc.Bytes()).ReadContextTagContents(3))(t)
		checkInteger(t, sub, 777)
		checkString(t, sub, "ctx")
	})
}

// TestApplicationTags tests application-specific tag encoding and decoding
func TestApplicationTags(t *testing.T) {
	t.Run("application tag 0 (LDAP BindRequest)", func(t *testing.T) {
		enc := NewBEREncoder(64)
		pos := enc.WriteApplicationTag(0, true)
		testutil.NoError(t, enc.WriteInteger(3)) // LDAP version
		testutil.NoError(t, enc.WriteOctetString([]byte("cn=admin")))
		testutil.NoError(t, enc.EndApplicationTag(pos))

		dec := NewBERDecoder(enc.Bytes())
		testutil.Equal(t, "length", testutil.Must(dec.ExpectApplicationTag(0))(t), 13)
		checkInteger(t, dec, 3)
		checkString(t, dec, "cn=admin")
	})

	t.Run("IsApplicationTag helper", func(t *testing.T) {
		enc := NewBEREncoder(64)
		pos := enc.WriteApplicationTag(3, true) // SearchRequest
		testutil.NoError(t, enc.WriteNull())
		testutil.NoError(t, enc.EndApplicationTag(pos))

		dec := NewBERDecoder(enc.Bytes())
		testutil.Equal(t, "IsApplicationTag(3)", dec.IsApplicationTag(3), true)
		testutil.Equal(t, "IsApplicationTag(0)", dec.IsApplicationTag(0), false)
	})

	t.Run("ReadApplicationTagContents", func(t *testing.T) {
		enc := NewBEREncoder(64)
		pos := enc.WriteApplicationTag(1, true)                      // BindResponse
		testutil.NoError(t, enc.WriteEnumerated(0))                  // resultCode = success
		testutil.NoError(t, enc.WriteOctetString([]byte("")))        // matchedDN
		testutil.NoError(t, enc.WriteOctetString([]byte("no bind"))) // diagnosticMessage
		testutil.NoError(t, enc.EndApplicationTag(pos))

		sub := testutil.Must(NewBERDecoder(enc.Bytes()).ReadApplicationTagContents(1))(t)
		testutil.Equal(t, "resultCode", testutil.Must(sub.ReadEnumerated())(t), 0)
		checkString(t, sub, "")
		checkString(t, sub, "no bind")
	})
}

// TestLDAPMessageStructure encodes and decodes a bind request in its message:
// SEQUENCE { messageID INTEGER, protocolOp CHOICE, controls [0] Controls OPTIONAL }
func TestLDAPMessageStructure(t *testing.T) {
	enc := NewBEREncoder(256)
	message := enc.BeginSequence()
	testutil.NoError(t, enc.WriteInteger(1)) // messageID
	bind := enc.WriteApplicationTag(0, true)
	testutil.NoError(t, enc.WriteInteger(3)) // version
	testutil.NoError(t, enc.WriteOctetString([]byte("cn=admin,dc=example,dc=com")))
	auth := enc.WriteContextTag(0, false) // simple authentication
	enc.WriteRaw([]byte("secret"))
	testutil.NoError(t, enc.EndContextTag(auth))
	testutil.NoError(t, enc.EndApplicationTag(bind))
	testutil.NoError(t, enc.EndSequence(message))

	dec := NewBERDecoder(enc.Bytes())
	testutil.Must(dec.ExpectSequence())(t)
	checkInteger(t, dec, 1)
	testutil.Must(dec.ExpectApplicationTag(0))(t)
	checkInteger(t, dec, 3)
	checkString(t, dec, "cn=admin,dc=example,dc=com")
	testutil.Equal(t, "length of the password", testutil.Must(dec.ExpectContextTag(0))(t), len("secret"))
}

// TestPeekTag tests the PeekTag functionality
func TestPeekTag(t *testing.T) {
	t.Run("peek without consuming", func(t *testing.T) {
		enc := NewBEREncoder(64)
		testutil.NoError(t, enc.WriteInteger(42))

		dec := NewBERDecoder(enc.Bytes())
		checkTag(t, dec, ClassUniversal, TypePrimitive, TagInteger)
		checkInteger(t, dec, 42)
	})

	t.Run("peek sequence tag", func(t *testing.T) {
		enc := NewBEREncoder(64)
		testutil.NoError(t, enc.EndSequence(enc.BeginSequence()))
		checkTag(t, NewBERDecoder(enc.Bytes()), ClassUniversal, TypeConstructed, TagSequence)
	})

	t.Run("peek context tag", func(t *testing.T) {
		enc := NewBEREncoder(64)
		testutil.NoError(t, enc.EndContextTag(enc.WriteContextTag(7, true)))
		checkTag(t, NewBERDecoder(enc.Bytes()), ClassContextSpecific, TypeConstructed, 7)
	})
}

// TestLengthEncodings tests the short and the long form of a length
func TestLengthEncodings(t *testing.T) {
	tests := []struct {
		name   string
		length int
		header []byte
	}{
		{"short form (0-127)", 50, []byte{0x30, 50}},
		{"last short form", 127, []byte{0x30, 0x7F}},
		{"long form with 1 byte (128-255)", 200, []byte{0x30, 0x81, 200}},
		{"long form with 2 bytes (256-65535)", 300, []byte{0x30, 0x82, 0x01, 0x2C}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			content := bytes.Repeat([]byte{0xAB}, tt.length)
			enc := NewBEREncoder(16)
			pos := enc.BeginSequence()
			enc.WriteRaw(content)
			testutil.NoError(t, enc.EndSequence(pos))
			checkBytes(t, enc, append(tt.header, content...)...)

			length := testutil.Must(NewBERDecoder(enc.Bytes()).ExpectSequence())(t)
			testutil.Equal(t, "length", length, tt.length)
		})
	}
}

// TestErrorCases tests error handling for constructed types
func TestErrorCases(t *testing.T) {
	tests := []struct {
		name   string
		data   []byte
		expect func(*BERDecoder) (int, error)
	}{
		{"ExpectSequence on an integer", []byte{0x02, 0x01, 0x2A}, (*BERDecoder).ExpectSequence},
		{"ExpectSet on a sequence", []byte{0x30, 0x00}, (*BERDecoder).ExpectSet},
		{"ExpectContextTag with a wrong number", []byte{0xA5, 0x00}, func(d *BERDecoder) (int, error) { return d.ExpectContextTag(3) }},
		{"ExpectApplicationTag with a wrong number", []byte{0x60, 0x00}, func(d *BERDecoder) (int, error) { return d.ExpectApplicationTag(1) }},
		{"sequence of 16 bytes without content", []byte{0x30, 0x10}, (*BERDecoder).ExpectSequence},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if length, err := tt.expect(NewBERDecoder(tt.data)); err == nil {
				t.Errorf("length = %d, want an error", length)
			}
		})
	}
}
