package server

import (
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
// and nothing else.
func createResultResponse(messageID, tag int, result *OperationResult) *ldap.LDAPMessage {
	encoder := ber.NewBEREncoder(128)
	if err := result.encode(encoder); err != nil {
		return nil
	}
	return &ldap.LDAPMessage{MessageID: messageID, Operation: &ldap.RawOperation{Tag: tag, Data: encoder.Bytes()}}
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
