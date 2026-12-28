package server

import (
	"errors"

	"github.com/KilimcininKorOglu/oba/internal/ber"
)

// PasswordModifyOID is the OID for the Password Modify extended operation.
// Per RFC 3062: "LDAP Password Modify Extended Operation"
const PasswordModifyOID = "1.3.6.1.4.1.4203.1.11.1"

var errPasswordModifyRequest = errors.New("server: invalid password modify request")

// PasswordModifyRequest represents a Password Modify extended request. A field
// that the client did not send is nil.
// Per RFC 3062:
// PasswdModifyRequestValue ::= SEQUENCE {
//
//	userIdentity    [0]  OCTET STRING OPTIONAL
//	oldPasswd       [1]  OCTET STRING OPTIONAL
//	newPasswd       [2]  OCTET STRING OPTIONAL
//
// }
type PasswordModifyRequest struct {
	// UserIdentity is the DN of the user. Without it the request is for the user
	// of the connection.
	UserIdentity []byte
	// OldPassword is the current password. The server must check it.
	OldPassword []byte
	// NewPassword is the new password. Without it the server generates one.
	NewPassword []byte
}

// ParsePasswordModifyRequest parses the value of a Password Modify request. A
// request without a value has no fields.
func ParsePasswordModifyRequest(value []byte) (*PasswordModifyRequest, error) {
	req := &PasswordModifyRequest{}
	if value == nil {
		return req, nil
	}
	decoder := ber.NewBERDecoder(value)
	sequence, err := decoder.ReadSequenceContents()
	if err != nil {
		return nil, err
	}
	if decoder.Remaining() > 0 {
		return nil, errPasswordModifyRequest
	}

	// The fields come in the order of their tags. An unknown field could change
	// what the client asks for, so the request fails.
	fields := []*[]byte{&req.UserIdentity, &req.OldPassword, &req.NewPassword}
	for next := 0; sequence.Remaining() > 0; {
		number, constructed, content, err := sequence.ReadTaggedValue()
		if err != nil {
			return nil, err
		}
		if constructed || number < next || number >= len(fields) {
			return nil, errPasswordModifyRequest
		}
		*fields[number] = content
		next = number + 1
	}
	return req, nil
}

// EncodeGeneratedPassword returns the value of a Password Modify response.
// Per RFC 3062:
// PasswdModifyResponseValue ::= SEQUENCE {
//
//	genPasswd       [0]     OCTET STRING OPTIONAL
//
// }
func EncodeGeneratedPassword(password string) ([]byte, error) {
	encoder := ber.NewBEREncoder(64)
	pos := encoder.BeginSequence()
	if err := encoder.WriteTaggedValue(0, false, []byte(password)); err != nil {
		return nil, err
	}
	if err := encoder.EndSequence(pos); err != nil {
		return nil, err
	}
	return encoder.Bytes(), nil
}
