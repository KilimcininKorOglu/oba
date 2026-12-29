package server

import (
	"errors"

	"github.com/KilimcininKorOglu/oba/internal/ber"
	"github.com/KilimcininKorOglu/oba/internal/ldap"
)

// encode writes the fields of LDAPResult.
func (r *OperationResult) encode(encoder *ber.BEREncoder) error {
	fields := ldap.LDAPResult{
		ResultCode:        r.ResultCode,
		MatchedDN:         r.MatchedDN,
		DiagnosticMessage: r.DiagnosticMessage,
		Referral:          r.Referral,
	}
	return fields.Encode(encoder)
}

// createResultResponse creates a response with the tag that holds an LDAPResult
// and nothing else, and the controls with the copies of the entry.
func createResultResponse(messageID, tag int, result *OperationResult) *ldap.LDAPMessage {
	encoder := ber.NewBEREncoder(128)
	if err := result.encode(encoder); err != nil {
		return nil
	}
	controls, err := result.copyControls()
	if err != nil {
		return nil
	}
	return &ldap.LDAPMessage{
		MessageID: messageID,
		Operation: &ldap.RawOperation{Tag: tag, Data: encoder.Bytes()},
		Controls:  controls,
	}
}

// copyControls returns the controls whose value is a SearchResultEntry (RFC 4527,
// 3.1 and 3.2).
func (r *OperationResult) copyControls() ([]ldap.Control, error) {
	var controls []ldap.Control
	for _, copied := range []struct {
		oid   string
		entry *SearchEntry
	}{{PreReadOID, r.PreRead}, {PostReadOID, r.PostRead}} {
		if copied.entry == nil {
			continue
		}
		encoder := ber.NewBEREncoder(256)
		pos := encoder.WriteApplicationTag(ldap.ApplicationSearchResultEntry, true)
		if err := errors.Join(copied.entry.encode(encoder), encoder.EndApplicationTag(pos)); err != nil {
			return nil, err
		}
		controls = append(controls, ldap.Control{OID: copied.oid, Value: encoder.Bytes()})
	}
	return controls, nil
}

// encode writes the contents of a SearchResultEntry.
//
//	SearchResultEntry ::= [APPLICATION 4] SEQUENCE {
//	    objectName      LDAPDN,
//	    attributes      PartialAttributeList }
func (e *SearchEntry) encode(encoder *ber.BEREncoder) error {
	if err := encoder.WriteOctetString([]byte(e.DN)); err != nil {
		return err
	}
	list := encoder.BeginSequence()
	for _, attribute := range e.Attributes {
		if err := encodeAttribute(encoder, attribute); err != nil {
			return err
		}
	}
	return encoder.EndSequence(list)
}

func encodeAttribute(encoder *ber.BEREncoder, attribute ldap.Attribute) error {
	pos := encoder.BeginSequence()
	if err := encoder.WriteOctetString([]byte(attribute.Type)); err != nil {
		return err
	}
	values := encoder.BeginSet()
	for _, value := range attribute.Values {
		if err := encoder.WriteOctetString(value); err != nil {
			return err
		}
	}
	return errors.Join(encoder.EndSet(values), encoder.EndSequence(pos))
}

// createReferenceResponse creates a SearchResultReference message.
//
//	SearchResultReference ::= [APPLICATION 19] SEQUENCE SIZE (1..MAX) OF uri URI
func createReferenceResponse(messageID int, uris []string) *ldap.LDAPMessage {
	encoder := ber.NewBEREncoder(128)
	for _, uri := range uris {
		if err := encoder.WriteOctetString([]byte(uri)); err != nil {
			return nil
		}
	}
	return &ldap.LDAPMessage{
		MessageID: messageID,
		Operation: &ldap.RawOperation{Tag: ldap.ApplicationSearchResultReference, Data: encoder.Bytes()},
	}
}
