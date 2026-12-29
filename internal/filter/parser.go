package filter

import (
	"encoding/hex"
	"errors"
	"strings"
)

// Parser errors
var (
	ErrEmptyFilter      = errors.New("empty filter")
	ErrInvalidFilter    = errors.New("invalid filter syntax")
	ErrUnbalancedParens = errors.New("unbalanced parentheses")
	ErrMissingAttribute = errors.New("missing attribute name")
	ErrMissingValue     = errors.New("missing filter value")
)

// Parse parses an LDAP filter string into a Filter structure.
// Supports RFC 4515 filter syntax:
//   - (attr=value)     - equality
//   - (attr=*)         - presence
//   - (attr=*val*)     - substring
//   - (attr>=value)    - greater or equal
//   - (attr<=value)    - less or equal
//   - (attr~=value)    - approximate match
//   - (attr:dn:rule:=value) - extensible match, each part before := can be absent
//   - (&(f1)(f2)...)   - AND
//   - (|(f1)(f2)...)   - OR
//   - (!(filter))      - NOT
//
// It also supports (&), which is always true, and (|), which is always false (RFC
// 4526).
func Parse(filterStr string) (*Filter, error) {
	filterStr = strings.TrimSpace(filterStr)
	if filterStr == "" {
		return nil, ErrEmptyFilter
	}

	return parseFilter(filterStr, 0)
}

// maxDepth is the number of filters that can be inside each other. It limits
// the stack that a filter from a client can use.
const maxDepth = 100

// parseFilter parses a filter that is inside depth other filters.
func parseFilter(s string, depth int) (*Filter, error) {
	if depth > maxDepth {
		return nil, ErrInvalidFilter
	}

	s = strings.TrimSpace(s)
	if s == "" {
		return nil, ErrEmptyFilter
	}

	// Must start and end with parentheses
	if !strings.HasPrefix(s, "(") || !strings.HasSuffix(s, ")") {
		// Try wrapping simple filters
		if !strings.Contains(s, "(") {
			s = "(" + s + ")"
		} else {
			return nil, ErrInvalidFilter
		}
	}

	// Remove outer parentheses
	inner := s[1 : len(s)-1]
	if inner == "" {
		return nil, ErrEmptyFilter
	}

	// Check for composite filters
	switch inner[0] {
	case '&':
		return parseListFilter(inner[1:], depth+1, NewAndFilter)
	case '|':
		return parseListFilter(inner[1:], depth+1, NewOrFilter)
	case '!':
		return parseNotFilter(inner[1:], depth+1)
	default:
		return parseSimpleFilter(inner)
	}
}

// parseListFilter parses the children of an AND or OR filter.
func parseListFilter(s string, depth int, newFilter func(...*Filter) *Filter) (*Filter, error) {
	children, err := parseFilterList(s, depth)
	if err != nil {
		return nil, err
	}
	return newFilter(children...), nil
}

func parseNotFilter(s string, depth int) (*Filter, error) {
	child, err := parseFilter(s, depth)
	if err != nil {
		return nil, err
	}
	return NewNotFilter(child), nil
}

func parseFilterList(s string, depth int) ([]*Filter, error) {
	var filters []*Filter
	s = strings.TrimSpace(s)

	for len(s) > 0 {
		if s[0] != '(' {
			return nil, ErrInvalidFilter
		}

		end := closingParen(s)
		if end == -1 {
			return nil, ErrUnbalancedParens
		}

		f, err := parseFilter(s[:end+1], depth)
		if err != nil {
			return nil, err
		}
		filters = append(filters, f)

		s = strings.TrimSpace(s[end+1:])
	}

	return filters, nil
}

// closingParen returns the index of the parenthesis that closes the first one,
// or -1.
func closingParen(s string) int {
	open := 0
	for i := range len(s) {
		switch s[i] {
		case '(':
			open++
		case ')':
			open--
			if open == 0 {
				return i
			}
		}
	}
	return -1
}

func parseSimpleFilter(s string) (*Filter, error) {
	// The first equals sign ends the attribute, because a value can contain
	// the text of an operator. The character before it can belong to the operator.
	attr, text, found := strings.Cut(s, "=")
	if !found || attr == "" || strings.ContainsAny(s, "()\x00") {
		return nil, ErrInvalidFilter // A value must escape these characters.
	}

	if names, extensible := strings.CutSuffix(attr, ":"); extensible {
		return parseExtensibleFilter(names, text)
	}
	return parseComparison(attr, text)
}

// parseComparison parses a filter with one of the operators =, >=, <= and ~=.
// The attribute still has the first character of the operator.
func parseComparison(attr, text string) (*Filter, error) {
	newFilter := NewEqualityFilter
	switch attr[len(attr)-1] {
	case '>':
		newFilter = NewGreaterOrEqualFilter
	case '<':
		newFilter = NewLessOrEqualFilter
	case '~':
		newFilter = NewApproxMatchFilter
	default:
		if strings.Contains(text, "*") {
			return parseWildcardFilter(strings.TrimSpace(attr), text)
		}
	}

	attr = strings.TrimSpace(strings.TrimRight(attr, "<>~"))
	if attr == "" {
		return nil, ErrMissingAttribute
	}
	value, err := unescape(text)
	if err != nil {
		return nil, err
	}
	return newFilter(attr, value), nil
}

// parseExtensibleFilter parses attr[:dn][:rule]:=value, in which the attribute or
// the rule can be absent.
func parseExtensibleFilter(names, text string) (*Filter, error) {
	attr, rest, hasMore := strings.Cut(strings.TrimSpace(names), ":")
	dnAttributes := false
	if name, after, more := strings.Cut(rest, ":"); strings.EqualFold(name, "dn") {
		dnAttributes, rest, hasMore = true, after, more
	}
	switch {
	case hasMore && rest == "", strings.Contains(rest, ":"), strings.Contains(text, "*"):
		return nil, ErrInvalidFilter
	case attr == "" && rest == "":
		return nil, ErrMissingAttribute
	}
	value, err := unescape(text)
	if err != nil {
		return nil, err
	}
	return NewExtensibleFilter(attr, rest, dnAttributes, value), nil
}

// parseWildcardFilter parses a presence filter (attr=*) or a substring filter.
func parseWildcardFilter(attr, text string) (*Filter, error) {
	if attr == "" {
		return nil, ErrMissingAttribute
	}
	if text == "*" {
		return NewPresentFilter(attr), nil
	}
	if strings.Trim(text, "*") == "" {
		return nil, ErrInvalidFilter // A substring filter has at least one text.
	}

	sf := &SubstringFilter{Attribute: attr}
	parts := strings.Split(text, "*")
	for i, part := range parts {
		if part == "" {
			continue
		}
		value, err := unescape(part)
		if err != nil {
			return nil, err
		}
		switch i {
		case 0:
			sf.Initial = value
		case len(parts) - 1:
			sf.Final = value
		default:
			sf.Any = append(sf.Any, value)
		}
	}
	return NewSubstringFilter(sf), nil
}

// unescape replaces each backslash with two hexadecimal digits by the byte they
// name (RFC 4515 section 3).
func unescape(s string) ([]byte, error) {
	value := make([]byte, 0, len(s))
	for {
		text, escaped, found := strings.Cut(s, `\`)
		value = append(value, text...)
		if !found {
			return value, nil
		}
		if len(escaped) < 2 {
			return nil, ErrInvalidFilter
		}
		char, err := hex.DecodeString(escaped[:2])
		if err != nil {
			return nil, ErrInvalidFilter
		}
		value = append(value, char...)
		s = escaped[2:]
	}
}
