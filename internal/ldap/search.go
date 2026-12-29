// Package ldap implements LDAP protocol message parsing and encoding
// as specified in RFC 4511.
package ldap

import (
	"errors"
	"math"

	"github.com/KilimcininKorOglu/oba/internal/ber"
)

// SearchScope represents the scope of an LDAP search operation
type SearchScope int

const (
	// ScopeBaseObject searches only the base object
	ScopeBaseObject SearchScope = 0
	// ScopeSingleLevel searches one level below the base object
	ScopeSingleLevel SearchScope = 1
	// ScopeWholeSubtree searches the entire subtree
	ScopeWholeSubtree SearchScope = 2
)

// String returns the string representation of the search scope
func (s SearchScope) String() string {
	switch s {
	case ScopeBaseObject:
		return "BaseObject"
	case ScopeSingleLevel:
		return "SingleLevel"
	case ScopeWholeSubtree:
		return "WholeSubtree"
	default:
		return "Unknown"
	}
}

// DerefAliases represents how aliases should be dereferenced during search
type DerefAliases int

const (
	// DerefNever never dereferences aliases
	DerefNever DerefAliases = 0
	// DerefInSearching dereferences aliases when searching subordinates
	DerefInSearching DerefAliases = 1
	// DerefFindingBaseObj dereferences aliases when finding the base object
	DerefFindingBaseObj DerefAliases = 2
	// DerefAlways always dereferences aliases
	DerefAlways DerefAliases = 3
)

// String returns the string representation of the deref aliases setting
func (d DerefAliases) String() string {
	switch d {
	case DerefNever:
		return "NeverDerefAliases"
	case DerefInSearching:
		return "DerefInSearching"
	case DerefFindingBaseObj:
		return "DerefFindingBaseObj"
	case DerefAlways:
		return "DerefAlways"
	default:
		return "Unknown"
	}
}

// Filter tag numbers (context-specific) per RFC 4511
const (
	FilterTagAnd             = 0 // [0] SET OF filter
	FilterTagOr              = 1 // [1] SET OF filter
	FilterTagNot             = 2 // [2] Filter
	FilterTagEquality        = 3 // [3] AttributeValueAssertion
	FilterTagSubstrings      = 4 // [4] SubstringFilter
	FilterTagGreaterOrEqual  = 5 // [5] AttributeValueAssertion
	FilterTagLessOrEqual     = 6 // [6] AttributeValueAssertion
	FilterTagPresent         = 7 // [7] AttributeDescription
	FilterTagApproxMatch     = 8 // [8] AttributeValueAssertion
	FilterTagExtensibleMatch = 9 // [9] MatchingRuleAssertion
)

// Substring filter component tags
const (
	SubstringInitial = 0 // [0] initial
	SubstringAny     = 1 // [1] any
	SubstringFinal   = 2 // [2] final
)

// SearchFilter represents an LDAP search filter
type SearchFilter struct {
	// Type is the filter type tag
	Type int
	// Attribute is the attribute name (for comparison filters)
	Attribute string
	// Value is the assertion value (for comparison filters)
	Value []byte
	// Children contains sub-filters (for AND/OR)
	Children []*SearchFilter
	// Child contains the negated filter (for NOT)
	Child *SearchFilter
	// Substrings contains substring components (for substring filter)
	Substrings *SubstringComponents
	// ExtensibleMatch contains extensible match components
	ExtensibleMatch *ExtensibleMatchComponents
}

// SubstringComponents represents the components of a substring filter
type SubstringComponents struct {
	// Initial is the initial substring (before first *)
	Initial []byte
	// Any contains middle substrings (between *s)
	Any [][]byte
	// Final is the final substring (after last *)
	Final []byte
}

// ExtensibleMatchComponents represents the components of an extensible match filter
type ExtensibleMatchComponents struct {
	// MatchingRule is the OID of the matching rule (optional)
	MatchingRule string
	// Type is the attribute type (optional)
	Type string
	// MatchValue is the assertion value
	MatchValue []byte
	// DNAttributes if true, also match against DN attributes
	DNAttributes bool
}

// SearchRequest represents an LDAP Search Request
// SearchRequest ::= [APPLICATION 3] SEQUENCE {
//
//	baseObject      LDAPDN,
//	scope           ENUMERATED { baseObject(0), singleLevel(1), wholeSubtree(2) },
//	derefAliases    ENUMERATED { neverDerefAliases(0), derefInSearching(1),
//	                             derefFindingBaseObj(2), derefAlways(3) },
//	sizeLimit       INTEGER (0 .. maxInt),
//	timeLimit       INTEGER (0 .. maxInt),
//	typesOnly       BOOLEAN,
//	filter          Filter,
//	attributes      AttributeSelection
//
// }
type SearchRequest struct {
	// BaseObject is the base DN for the search
	BaseObject string
	// Scope is the search scope
	Scope SearchScope
	// DerefAliases specifies how aliases should be dereferenced
	DerefAliases DerefAliases
	// SizeLimit is the maximum number of entries to return (0 = no limit)
	SizeLimit int
	// TimeLimit is the maximum time in seconds (0 = no limit)
	TimeLimit int
	// TypesOnly if true, only attribute types are returned (no values)
	TypesOnly bool
	// Filter is the search filter
	Filter *SearchFilter
	// Attributes is the list of attributes to return (empty = all user attributes)
	Attributes []string

	// Paged tells that the client reads the result in pages (RFC 2696). It comes
	// from a control and not from the operation.
	Paged bool
	// Sort is the wanted order of the result, or nil (RFC 2891). It comes from a
	// control as well.
	Sort *Sort

	Options Options
}

// Sort asks for a sorted result.
type Sort struct {
	Keys []SortKey // The most important one first
	// Critical tells that the client does not want an unsorted result.
	Critical bool
}

// SortKey is an attribute to sort by.
type SortKey struct {
	Attribute string
	Rule      string // The name or OID of an ordering rule, "" for that of the attribute
	Reverse   bool
}

// Errors for SearchRequest parsing
var (
	// ErrInvalidSearchScope is returned when the search scope is invalid
	ErrInvalidSearchScope = errors.New("ldap: invalid search scope")
	// ErrInvalidDerefAliases is returned when the deref aliases value is invalid
	ErrInvalidDerefAliases = errors.New("ldap: invalid deref aliases value")
	// ErrInvalidLimit is returned when the size or time limit is out of range
	ErrInvalidLimit = errors.New("ldap: limit must be between 0 and 2147483647")
	// ErrInvalidFilter is returned when the filter is malformed
	ErrInvalidFilter = errors.New("ldap: invalid search filter")
	// ErrInvalidSubstringFilter is returned when a substring filter is malformed
	ErrInvalidSubstringFilter = errors.New("ldap: invalid substring filter")
)

// ParseSearchRequest parses a SearchRequest from raw operation data.
// The data should be the contents of the APPLICATION 3 tag (without the tag and length).
func ParseSearchRequest(data []byte) (*SearchRequest, error) {
	if len(data) == 0 {
		return nil, NewParseError(0, "empty search request data", nil)
	}

	decoder := ber.NewBERDecoder(data)
	req := &SearchRequest{}

	if err := req.parseTarget(decoder); err != nil {
		return nil, err
	}
	if err := req.parseLimits(decoder); err != nil {
		return nil, err
	}

	// Read filter (context-specific tagged)
	filter, err := parseSearchFilter(decoder, 0)
	if err != nil {
		return nil, NewParseError(decoder.Offset(), "failed to read filter", err)
	}
	req.Filter = filter

	// Read attributes (SEQUENCE OF AttributeDescription)
	attributes, err := decoder.ReadSequenceContents()
	if err != nil {
		return nil, NewParseError(decoder.Offset(), "failed to read attributes sequence", err)
	}
	for attributes.Remaining() > 0 {
		attribute, err := attributes.ReadOctetString()
		if err != nil {
			return nil, NewParseError(attributes.Offset(), "failed to read attribute", err)
		}
		req.Attributes = append(req.Attributes, string(attribute))
	}

	return req, nil
}

// parseTarget reads the baseObject, the scope and the derefAliases.
func (r *SearchRequest) parseTarget(decoder *ber.BERDecoder) error {
	base, err := decoder.ReadOctetString()
	if err != nil {
		return NewParseError(decoder.Offset(), "failed to read baseObject", err)
	}
	r.BaseObject = string(base)

	scope, err := decoder.ReadEnumerated()
	if err != nil {
		return NewParseError(decoder.Offset(), "failed to read scope", err)
	}
	if scope < 0 || scope > 2 {
		return ErrInvalidSearchScope
	}
	r.Scope = SearchScope(scope)

	deref, err := decoder.ReadEnumerated()
	if err != nil {
		return NewParseError(decoder.Offset(), "failed to read derefAliases", err)
	}
	if deref < 0 || deref > 3 {
		return ErrInvalidDerefAliases
	}
	r.DerefAliases = DerefAliases(deref)
	return nil
}

// parseLimits reads the sizeLimit, the timeLimit and the typesOnly flag.
func (r *SearchRequest) parseLimits(decoder *ber.BERDecoder) error {
	var err error
	if r.SizeLimit, err = readLimit(decoder); err != nil {
		return NewParseError(decoder.Offset(), "failed to read sizeLimit", err)
	}
	if r.TimeLimit, err = readLimit(decoder); err != nil {
		return NewParseError(decoder.Offset(), "failed to read timeLimit", err)
	}
	r.TypesOnly, err = decoder.ReadBoolean()
	if err != nil {
		return NewParseError(decoder.Offset(), "failed to read typesOnly", err)
	}
	return nil
}

// readLimit reads an INTEGER (0 .. maxInt).
func readLimit(decoder *ber.BERDecoder) (int, error) {
	limit, err := decoder.ReadInteger()
	if err != nil {
		return 0, err
	}
	if limit < 0 || limit > math.MaxInt32 {
		return 0, ErrInvalidLimit
	}
	return int(limit), nil
}

// maxFilterDepth is the number of filters that can be inside each other. A
// client that did not bind can send a filter, so the parser must not use stack
// for each level of a large message.
const maxFilterDepth = 100

// parseSearchFilter parses a search filter that is inside depth other filters.
func parseSearchFilter(decoder *ber.BERDecoder, depth int) (*SearchFilter, error) {
	tagNum, data, err := readFilterTag(decoder, depth)
	if err != nil {
		return nil, err
	}

	filter := &SearchFilter{Type: tagNum}
	contents := ber.NewBERDecoder(data)

	switch tagNum {
	case FilterTagAnd, FilterTagOr:
		filter.Children, err = parseFilterSet(contents, depth+1)
	case FilterTagNot:
		filter.Child, err = parseOnlyFilter(contents, depth+1)
	case FilterTagEquality, FilterTagGreaterOrEqual, FilterTagLessOrEqual, FilterTagApproxMatch:
		filter.Attribute, filter.Value, err = parseAssertion(contents)
	case FilterTagSubstrings:
		filter.Substrings, filter.Attribute, err = parseSubstringFilter(contents)
	case FilterTagPresent:
		filter.Attribute = string(data)
	case FilterTagExtensibleMatch:
		filter.ExtensibleMatch, err = parseExtensibleMatch(contents)
	default:
		err = NewParseError(decoder.Offset(), "unknown filter type", ErrInvalidFilter)
	}
	if err != nil {
		return nil, err
	}
	return filter, nil
}

// parseOnlyFilter parses the filter of a NOT filter, which holds exactly one.
func parseOnlyFilter(decoder *ber.BERDecoder, depth int) (*SearchFilter, error) {
	filter, err := parseSearchFilter(decoder, depth)
	if err == nil && decoder.Remaining() > 0 {
		return nil, NewParseError(decoder.Offset(), "a NOT filter has one filter", ErrInvalidFilter)
	}
	return filter, err
}

// readFilterTag reads the type and the contents of a filter. The contents are
// not a copy, because a copy for each level multiplies the memory.
func readFilterTag(decoder *ber.BERDecoder, depth int) (tagNum int, data []byte, err error) {
	if depth > maxFilterDepth {
		return 0, nil, NewParseError(decoder.Offset(), "filter is nested too deeply", ErrInvalidFilter)
	}
	tagNum, constructed, data, err := decoder.ReadTaggedView()
	if err != nil {
		return 0, nil, err
	}
	// Only the present filter is a plain value.
	if constructed == (tagNum == FilterTagPresent) {
		return 0, nil, NewParseError(decoder.Offset(), "filter has the wrong encoding form", ErrInvalidFilter)
	}
	return tagNum, data, nil
}

// parseFilterSet parses the SET OF Filter of an AND or OR filter.
func parseFilterSet(decoder *ber.BERDecoder, depth int) ([]*SearchFilter, error) {
	var filters []*SearchFilter
	for decoder.Remaining() > 0 {
		filter, err := parseSearchFilter(decoder, depth)
		if err != nil {
			return nil, err
		}
		filters = append(filters, filter)
	}
	return filters, nil
}

// parseAssertion parses an AttributeValueAssertion:
// SEQUENCE { attributeDesc, assertionValue }
func parseAssertion(decoder *ber.BERDecoder) (attribute string, value []byte, err error) {
	name, err := decoder.ReadOctetString()
	if err != nil {
		return "", nil, NewParseError(decoder.Offset(), "failed to read filter attribute", err)
	}
	value, err = decoder.ReadOctetString()
	if err != nil {
		return "", nil, NewParseError(decoder.Offset(), "failed to read filter value", err)
	}
	return string(name), value, nil
}

// parseSubstringFilter parses a substring filter
func parseSubstringFilter(decoder *ber.BERDecoder) (*SubstringComponents, string, error) {
	// Read attribute type (OCTET STRING)
	attrBytes, err := decoder.ReadOctetString()
	if err != nil {
		return nil, "", NewParseError(decoder.Offset(), "failed to read substring attribute", err)
	}
	attr := string(attrBytes)

	// Read substrings SEQUENCE
	subSeqLen, err := decoder.ExpectSequence()
	if err != nil {
		return nil, "", NewParseError(decoder.Offset(), "failed to read substrings sequence", err)
	}

	subEnd := decoder.Offset() + subSeqLen
	components := &SubstringComponents{}

	for decoder.Offset() < subEnd {
		// Read context-specific tag
		tagNum, _, value, err := decoder.ReadTaggedValue()
		if err != nil {
			return nil, "", NewParseError(decoder.Offset(), "failed to read substring component", err)
		}
		if !components.add(tagNum, value) {
			return nil, "", NewParseError(decoder.Offset(), "unexpected substring component", ErrInvalidSubstringFilter)
		}
	}
	if components.isEmpty() {
		return nil, "", NewParseError(decoder.Offset(), "substring filter without a component", ErrInvalidSubstringFilter)
	}

	return components, attr, nil
}

func (c *SubstringComponents) isEmpty() bool {
	return c.Initial == nil && c.Any == nil && c.Final == nil
}

// add takes the next component. It returns false for one that cannot come here:
// initial is only the first and final only the last (RFC 4511, 4.5.1.7.2).
func (c *SubstringComponents) add(tag int, value []byte) bool {
	switch {
	case c.Final != nil:
		return false
	case tag == SubstringInitial && c.isEmpty():
		c.Initial = value
	case tag == SubstringAny:
		c.Any = append(c.Any, value)
	case tag == SubstringFinal:
		c.Final = value
	default:
		return false
	}
	return true
}

// Extensible match component tags
const (
	ExtMatchMatchingRule = 1 // [1] matchingRule
	ExtMatchType         = 2 // [2] type
	ExtMatchMatchValue   = 3 // [3] matchValue
	ExtMatchDNAttributes = 4 // [4] dnAttributes
)

// parseExtensibleMatch parses an extensible match filter. It has a value and at
// least one of the type and the rule (RFC 4511, 4.5.1.7.7).
func parseExtensibleMatch(decoder *ber.BERDecoder) (*ExtensibleMatchComponents, error) {
	parts := make(map[int][]byte)
	for last := 0; decoder.Remaining() > 0; {
		tagNum, _, value, err := decoder.ReadTaggedValue()
		if err != nil {
			return nil, NewParseError(decoder.Offset(), "failed to read extensible match component", err)
		}
		if tagNum <= last {
			return nil, NewParseError(decoder.Offset(), "wrong order of the extensible match components", ErrInvalidFilter)
		}
		last, parts[tagNum] = tagNum, value
	}

	value, hasValue := parts[ExtMatchMatchValue]
	components := &ExtensibleMatchComponents{
		MatchingRule: string(parts[ExtMatchMatchingRule]),
		Type:         string(parts[ExtMatchType]),
		MatchValue:   value,
	}
	if !hasValue || components.MatchingRule == "" && components.Type == "" {
		return nil, NewParseError(decoder.Offset(), "an extensible match needs a value and a type or a rule", ErrInvalidFilter)
	}
	if inName, present := parts[ExtMatchDNAttributes]; present {
		if len(inName) != 1 {
			return nil, NewParseError(decoder.Offset(), "dnAttributes is no boolean", ErrInvalidFilter)
		}
		components.DNAttributes = inName[0] != 0
	}
	return components, nil
}
