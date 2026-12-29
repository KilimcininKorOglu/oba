package server

import (
	"errors"

	"github.com/KilimcininKorOglu/oba/internal/ber"
	"github.com/KilimcininKorOglu/oba/internal/ldap"
)

// The controls for a sorted search result (RFC 2891).
const (
	SortRequestOID  = "1.2.840.113556.1.4.473"
	SortResponseOID = "1.2.840.113556.1.4.474"
)

// ErrInvalidSortKeys is returned for a control with a wrong list of sort keys.
var ErrInvalidSortKeys = errors.New("server: invalid sort keys")

const (
	sortRuleTag      = 0
	sortReverseTag   = 1
	sortAttributeTag = 0
)

// ParseSortControl reads the value of the request control.
//
//	SortKeyList ::= SEQUENCE OF SEQUENCE {
//	    attributeType   AttributeDescription,
//	    orderingRule    [0] MatchingRuleId OPTIONAL,
//	    reverseOrder    [1] BOOLEAN DEFAULT FALSE }
func ParseSortControl(ctrl ldap.Control) (*ldap.Sort, error) {
	list, err := ber.NewBERDecoder(ctrl.Value).ReadSequenceContents()
	if err != nil {
		return nil, err
	}
	sort := &ldap.Sort{Critical: ctrl.Criticality}
	for list.Remaining() > 0 {
		fields, err := list.ReadSequenceContents()
		if err != nil {
			return nil, err
		}
		key, err := parseSortKey(fields)
		if err != nil {
			return nil, err
		}
		sort.Keys = append(sort.Keys, key)
	}
	if len(sort.Keys) == 0 {
		return nil, ErrInvalidSortKeys
	}
	return sort, nil
}

func parseSortKey(fields *ber.BERDecoder) (key ldap.SortKey, err error) {
	attribute, err := fields.ReadOctetString()
	if err != nil {
		return key, err
	}
	key.Attribute = string(attribute)
	for next := sortRuleTag; fields.Remaining() > 0; {
		tag, constructed, value, err := fields.ReadTaggedView()
		if err != nil {
			return key, err
		}
		switch {
		case constructed || tag < next || len(value) == 0:
			return key, ErrInvalidSortKeys
		case tag == sortRuleTag:
			key.Rule = string(value)
		case tag == sortReverseTag && len(value) == 1:
			key.Reverse = value[0] != 0
		default:
			return key, ErrInvalidSortKeys
		}
		next = tag + 1
	}
	return key, nil
}

// FindSortControl returns the control of a request, or nil when there is none.
func FindSortControl(controls []ldap.Control) (*ldap.Sort, error) {
	for _, ctrl := range controls {
		if ctrl.OID == SortRequestOID {
			return ParseSortControl(ctrl)
		}
	}
	return nil, nil
}

// SortResult tells the client if the result is sorted.
//
//	SortResult ::= SEQUENCE {
//	    sortResult      ENUMERATED,
//	    attributeType   [0] AttributeDescription OPTIONAL }
type SortResult struct {
	Code      ldap.ResultCode
	Attribute string // The first key with an error
}

// Encode returns the value of the response control.
func (r *SortResult) Encode() ([]byte, error) {
	encoder := ber.NewBEREncoder(32)
	pos := encoder.BeginSequence()
	err := encoder.WriteEnumerated(int64(r.Code))
	if r.Attribute != "" {
		err = errors.Join(err, encoder.WriteTaggedValue(sortAttributeTag, false, []byte(r.Attribute)))
	}
	err = errors.Join(err, encoder.EndSequence(pos))
	return encoder.Bytes(), err
}

// addSortResult adds the response control. RFC 2891, 2: it stays out when the
// search failed or found nothing. A search that ends at the size limit gives the
// first entries of the order.
func (r *SearchResult) addSortResult(sorted *SortResult) {
	isRefusal := r.ResultCode == ldap.ResultUnavailableCriticalExtension
	hasEntries := len(r.Entries) > 0 && (r.ResultCode == ldap.ResultSuccess || r.ResultCode == ldap.ResultSizeLimitExceeded)
	if sorted != nil && (isRefusal || hasEntries) {
		r.addControl(SortResponseOID, sorted)
	}
}
