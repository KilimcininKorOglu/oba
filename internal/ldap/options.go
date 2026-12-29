package ldap

import "github.com/KilimcininKorOglu/oba/internal/ber"

// Options change how the server performs an operation. They come from the login and
// the controls of the request and not from the operation.
type Options struct {
	// User is the DN of the user whose rights the operation has, or "" for an
	// anonymous one. It is the login or the user that Proxy names.
	User string

	// Proxy is the identity of the user in whose name the client works (RFC 4370).
	// Nil when it works in its own.
	Proxy *string

	// ManageDSA treats referral entries as normal ones (RFC 3296, 3).
	ManageDSA bool

	// Assertion must be true for the entry of the request (RFC 4528). Nil when the
	// client asserts nothing.
	Assertion *SearchFilter

	// PreRead and PostRead ask for a copy of the changed entry (RFC 4527). Nil when
	// the client wants none.
	PreRead, PostRead *AttributeSelection

	// Transaction is the identifier of the transaction that the update is part of
	// (RFC 5805). Nil when it is part of none.
	Transaction []byte
}

// AttributeSelection names the attributes that a client wants (RFC 4511, 4.5.1).
type AttributeSelection []string

// ParseFilter reads a value that holds one encoded filter.
func ParseFilter(value []byte) (*SearchFilter, error) {
	return parseOnlyFilter(ber.NewBERDecoder(value), 0)
}

// ParseAttributeSelection reads a value that holds one encoded AttributeSelection.
func ParseAttributeSelection(value []byte) (*AttributeSelection, error) {
	decoder := ber.NewBERDecoder(value)
	selection, err := readAttributeSelection(decoder)
	if err == nil && decoder.Remaining() > 0 {
		return nil, NewParseError(decoder.Offset(), "data after the attributes", nil)
	}
	return &selection, err
}

func readAttributeSelection(decoder *ber.BERDecoder) (AttributeSelection, error) {
	attributes, err := decoder.ReadSequenceContents()
	if err != nil {
		return nil, NewParseError(decoder.Offset(), "failed to read attributes sequence", err)
	}
	var selection AttributeSelection
	for attributes.Remaining() > 0 {
		attribute, err := attributes.ReadOctetString()
		if err != nil {
			return nil, NewParseError(attributes.Offset(), "failed to read attribute", err)
		}
		selection = append(selection, string(attribute))
	}
	return selection, nil
}
