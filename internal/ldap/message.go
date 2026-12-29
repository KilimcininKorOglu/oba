// Package ldap implements LDAP protocol message parsing and encoding
// as specified in RFC 4511.
package ldap

import (
	"bytes"

	"github.com/KilimcininKorOglu/oba/internal/ber"
)

// ParseLDAPMessage parses a BER-encoded LDAP message envelope.
// Per RFC 4511 Section 4.1.1:
// LDAPMessage ::= SEQUENCE {
//
//	messageID       MessageID,
//	protocolOp      CHOICE { ... },
//	controls        [0] Controls OPTIONAL
//
// }
func ParseLDAPMessage(data []byte) (*LDAPMessage, error) {
	if len(data) == 0 {
		return nil, ErrEmptyMessage
	}

	decoder := ber.NewBERDecoder(data)

	// Read the outer SEQUENCE tag and length
	seqLength, err := decoder.ExpectSequence()
	if err != nil {
		return nil, NewParseError(0, "expected SEQUENCE for LDAPMessage", err)
	}

	// Calculate the end of the sequence content
	seqContentStart := decoder.Offset()
	seqContentEnd := seqContentStart + seqLength

	// Read messageID (INTEGER)
	msgID, err := decoder.ReadInteger()
	if err != nil {
		return nil, NewParseError(decoder.Offset(), "failed to read messageID", err)
	}

	// Validate message ID range per RFC 4511
	if msgID < MinMessageID || msgID > MaxMessageID {
		return nil, ErrInvalidMessageID
	}

	operation, err := parseOperation(decoder, data)
	if err != nil {
		return nil, err
	}
	msg := &LDAPMessage{
		MessageID: int(msgID),
		Operation: operation,
	}

	// The optional controls follow the operation.
	operationEnd := decoder.Offset()
	if operationEnd < seqContentEnd {
		rest := ber.NewBERDecoder(data[operationEnd:seqContentEnd])
		if rest.IsContextTag(ContextTagControls) {
			msg.Controls, err = parseControls(rest)
			if err != nil {
				return nil, NewParseError(operationEnd, "failed to parse controls", err)
			}
		}
	}

	return msg, nil
}

// parseOperation reads the protocolOp and copies its contents from data, which
// is the data of the decoder.
func parseOperation(decoder *ber.BERDecoder, data []byte) (*RawOperation, error) {
	tagOffset := decoder.Offset()
	class, constructed, tagNum, err := decoder.ReadTag()
	if err != nil {
		return nil, NewParseError(tagOffset, "failed to read protocolOp tag", err)
	}
	if class != ber.ClassApplication {
		return nil, NewParseError(tagOffset, "protocolOp must have APPLICATION tag class", ErrInvalidOperation)
	}
	if (constructed == ber.TypeConstructed) != isConstructedOperation(tagNum) {
		return nil, NewParseError(tagOffset, "protocolOp has the wrong encoding form", ErrInvalidOperation)
	}

	length, err := decoder.ReadLength()
	if err != nil {
		return nil, NewParseError(decoder.Offset(), "failed to read protocolOp length", err)
	}
	start := decoder.Offset()
	if length > len(data)-start {
		return nil, NewParseError(start, "truncated protocolOp data", ber.ErrUnexpectedEOF)
	}
	decoder.SetOffset(start + length)

	return &RawOperation{Tag: tagNum, Data: bytes.Clone(data[start : start+length])}, nil
}

// parseControls parses the Controls field from the decoder.
// Controls ::= SEQUENCE OF control Control
func parseControls(decoder *ber.BERDecoder) ([]Control, error) {
	contents, err := decoder.ReadContextTagContents(ContextTagControls)
	if err != nil {
		return nil, err
	}
	if wrapped := wrappedControls(contents); wrapped != nil {
		contents = wrapped
	}

	var controls []Control
	for contents.Remaining() > 0 {
		ctrl, err := parseControl(contents)
		if err != nil {
			return nil, err
		}
		controls = append(controls, ctrl)
	}
	return controls, nil
}

// wrappedControls returns the contents of the extra SEQUENCE that some clients
// put around the controls, or nil. A control itself begins with its OID.
func wrappedControls(decoder *ber.BERDecoder) *ber.BERDecoder {
	start := decoder.Offset()
	sequence, err := decoder.ReadSequenceContents()
	decoder.SetOffset(start)
	if err != nil || nextIsUniversal(sequence, ber.TagOctetString) {
		return nil
	}
	return sequence
}

// nextIsUniversal reports whether the next element has the given universal tag.
func nextIsUniversal(decoder *ber.BERDecoder, tag int) bool {
	class, _, number, err := decoder.PeekTag()
	return err == nil && class == ber.ClassUniversal && number == tag
}

// parseControl parses a single Control from the decoder.
// Control ::= SEQUENCE {
//
//	controlType             LDAPOID,
//	criticality             BOOLEAN DEFAULT FALSE,
//	controlValue            OCTET STRING OPTIONAL
//
// }
func parseControl(decoder *ber.BERDecoder) (Control, error) {
	ctrl := Control{
		Criticality: false, // DEFAULT FALSE
	}

	// Read the Control SEQUENCE
	ctrlSeqDecoder, err := decoder.ReadSequenceContents()
	if err != nil {
		return ctrl, err
	}

	// Read controlType (LDAPOID - encoded as OCTET STRING)
	oidBytes, err := ctrlSeqDecoder.ReadOctetString()
	if err != nil {
		return ctrl, NewParseError(ctrlSeqDecoder.Offset(), "failed to read control OID", err)
	}
	ctrl.OID = string(oidBytes)

	// Check for optional criticality (BOOLEAN)
	if nextIsUniversal(ctrlSeqDecoder, ber.TagBoolean) {
		ctrl.Criticality, err = ctrlSeqDecoder.ReadBoolean()
		if err != nil {
			return ctrl, NewParseError(ctrlSeqDecoder.Offset(), "failed to read control criticality", err)
		}
	}

	// Check for optional controlValue (OCTET STRING)
	if nextIsUniversal(ctrlSeqDecoder, ber.TagOctetString) {
		ctrl.Value, err = ctrlSeqDecoder.ReadOctetString()
		if err != nil {
			return ctrl, NewParseError(ctrlSeqDecoder.Offset(), "failed to read control value", err)
		}
	}

	return ctrl, nil
}

// Encode encodes the LDAPMessage to BER format.
func (m *LDAPMessage) Encode() ([]byte, error) {
	// Validate message ID
	if m.MessageID < MinMessageID || m.MessageID > MaxMessageID {
		return nil, ErrInvalidMessageID
	}

	// Validate operation
	if m.Operation == nil {
		return nil, ErrMissingOperation
	}

	encoder := ber.NewBEREncoder(256)

	// Start the outer SEQUENCE
	seqPos := encoder.BeginSequence()

	// Write messageID (INTEGER)
	if err := encoder.WriteInteger(int64(m.MessageID)); err != nil {
		return nil, err
	}

	// Write protocolOp (APPLICATION tagged)
	// Determine if the operation is constructed based on the tag
	// Most LDAP operations are constructed (SEQUENCE-like)
	constructed := isConstructedOperation(m.Operation.Tag)
	appPos := encoder.WriteApplicationTag(m.Operation.Tag, constructed)
	encoder.WriteRaw(m.Operation.Data)
	if err := encoder.EndApplicationTag(appPos); err != nil {
		return nil, err
	}

	// Write controls if present
	if len(m.Controls) > 0 {
		if err := encodeControls(encoder, m.Controls); err != nil {
			return nil, err
		}
	}

	// End the outer SEQUENCE
	if err := encoder.EndSequence(seqPos); err != nil {
		return nil, err
	}

	return encoder.Bytes(), nil
}

// isConstructedOperation returns true if the operation type is constructed
func isConstructedOperation(tag int) bool {
	switch tag {
	case ApplicationUnbindRequest:
		// UnbindRequest is NULL (primitive)
		return false
	case ApplicationAbandonRequest:
		// AbandonRequest is INTEGER (primitive)
		return false
	case ApplicationDelRequest:
		// DelRequest is LDAPDN (OCTET STRING, primitive)
		return false
	default:
		// Most operations are SEQUENCE (constructed)
		return true
	}
}

// encodeControls encodes the Controls field. The tag [0] is implicit: it
// replaces the tag of the SEQUENCE OF, so the controls follow it directly.
func encodeControls(encoder *ber.BEREncoder, controls []Control) error {
	ctxPos := encoder.WriteContextTag(ContextTagControls, true)
	if err := encodeEach(encoder, controls); err != nil {
		return err
	}
	return encoder.EndContextTag(ctxPos)
}

// WriteControls writes controls as a value of the type Controls, which is a
// SEQUENCE OF. Only the field of a message has another tag.
func WriteControls(encoder *ber.BEREncoder, controls []Control) error {
	pos := encoder.BeginSequence()
	if err := encodeEach(encoder, controls); err != nil {
		return err
	}
	return encoder.EndSequence(pos)
}

func encodeEach(encoder *ber.BEREncoder, controls []Control) error {
	for _, ctrl := range controls {
		if err := encodeControl(encoder, ctrl); err != nil {
			return err
		}
	}
	return nil
}

// encodeControl encodes a single Control.
func encodeControl(encoder *ber.BEREncoder, ctrl Control) error {
	// Start Control SEQUENCE
	seqPos := encoder.BeginSequence()

	// Write controlType (LDAPOID as OCTET STRING)
	if err := encoder.WriteOctetString([]byte(ctrl.OID)); err != nil {
		return err
	}

	// Write criticality if true (omit if false since it's the default)
	if ctrl.Criticality {
		if err := encoder.WriteBoolean(true); err != nil {
			return err
		}
	}

	// Write controlValue if present. An empty value is not an absent one.
	if ctrl.Value != nil {
		if err := encoder.WriteOctetString(ctrl.Value); err != nil {
			return err
		}
	}

	return encoder.EndSequence(seqPos)
}
