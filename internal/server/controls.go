package server

import (
	"errors"
	"fmt"
	"maps"
	"math"
	"slices"

	"github.com/KilimcininKorOglu/oba/internal/ber"
	"github.com/KilimcininKorOglu/oba/internal/ldap"
)

const (
	// PagedResultsOID names the control for a search result in pages (RFC 2696).
	PagedResultsOID = "1.2.840.113556.1.4.319"

	// ManageDsaITOID names the control that makes referral entries normal ones (RFC
	// 3296, 3).
	ManageDsaITOID = "2.16.840.1.113730.3.4.2"

	// AssertionOID names the control with a condition for the operation (RFC 4528).
	AssertionOID = "1.3.6.1.1.12"

	// PreReadOID and PostReadOID name the controls for a copy of the entry from
	// before or after a change (RFC 4527). The response has the same ones.
	PreReadOID  = "1.3.6.1.1.13.1"
	PostReadOID = "1.3.6.1.1.13.2"
)

// errControlValue is returned for a control with a wrong value.
var errControlValue = errors.New("server: wrong value of the control")

// readOptions returns what the controls of a request change for its operation. It
// ignores those that do not fit the operation, because they are not critical.
func (op operation) readOptions(controls []ldap.Control) (ldap.Options, error) {
	var options ldap.Options
	for _, control := range controls {
		if !slices.Contains(op.controls, control.OID) {
			continue
		}
		if err := readOption(&options, control); err != nil {
			return options, fmt.Errorf("%w %s: %w", errControlValue, control.OID, err)
		}
	}
	return options, nil
}

func readOption(options *ldap.Options, control ldap.Control) (err error) {
	switch control.OID {
	case ManageDsaITOID:
		options.ManageDSA = true
		if len(control.Value) > 0 {
			err = errors.New("it must have none")
		}
	case AssertionOID:
		options.Assertion, err = ldap.ParseFilter(control.Value)
	case PreReadOID:
		options.PreRead, err = ldap.ParseAttributeSelection(control.Value)
	case PostReadOID:
		options.PostRead, err = ldap.ParseAttributeSelection(control.Value)
	case ProxyOID:
		identity := string(control.Value)
		options.Proxy = &identity
		if control.Value == nil { // RFC 4370, 3
			err = errors.New("it must name the user")
		}
	case TransactionOID:
		options.Transaction = append([]byte{}, control.Value...)
		if !control.Criticality { // RFC 5805, 2.2
			err = errors.New("it must be critical")
		}
	}
	return err
}

// ErrInvalidPageSize is returned for a page size outside of 0..maxInt.
var ErrInvalidPageSize = errors.New("server: invalid page size")

// SupportedControls returns the OIDs of all controls that an operation takes, for
// the root DSE.
func SupportedControls() []string {
	found := make(map[string]bool)
	for _, op := range operations {
		for _, oid := range op.controls {
			found[oid] = true
		}
	}
	return slices.Sorted(maps.Keys(found))
}

// PagedResultsControl asks for one page of a search result, and tells in the
// response how to get the next one (RFC 2696).
//
//	realSearchControlValue ::= SEQUENCE {
//	    size            INTEGER (0..maxInt),
//	                            -- requested page size from client
//	                            -- result set size estimate from server
//	    cookie          OCTET STRING }
type PagedResultsControl struct {
	Size int32
	// Cookie names an open search. It is empty in the first request and in the
	// response with the last page.
	Cookie      []byte
	Criticality bool
}

// ParsePagedResultsControl reads the value of the control.
func ParsePagedResultsControl(ctrl ldap.Control) (*PagedResultsControl, error) {
	value, err := ber.NewBERDecoder(ctrl.Value).ReadSequenceContents()
	if err != nil {
		return nil, err
	}
	size, err := value.ReadInteger()
	if err != nil {
		return nil, err
	}
	if size < 0 || size > math.MaxInt32 {
		return nil, fmt.Errorf("%w: %d", ErrInvalidPageSize, size)
	}
	cookie, err := value.ReadOctetString()
	if err != nil {
		return nil, err
	}
	return &PagedResultsControl{Size: int32(size), Cookie: cookie, Criticality: ctrl.Criticality}, nil
}

// Encode returns the value of the control.
func (p *PagedResultsControl) Encode() ([]byte, error) {
	encoder := ber.NewBEREncoder(64)
	pos := encoder.BeginSequence()
	err := errors.Join(
		encoder.WriteInteger(int64(p.Size)),
		encoder.WriteOctetString(p.Cookie),
		encoder.EndSequence(pos),
	)
	return encoder.Bytes(), err
}

// FindPagedResultsControl returns the control of a request, or nil when there is
// none.
func FindPagedResultsControl(controls []ldap.Control) (*PagedResultsControl, error) {
	for _, ctrl := range controls {
		if ctrl.OID == PagedResultsOID {
			return ParsePagedResultsControl(ctrl)
		}
	}
	return nil, nil
}
