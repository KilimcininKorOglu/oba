package filter

import (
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
//   - (&(f1)(f2)...)   - AND
//   - (|(f1)(f2)...)   - OR
//   - (!(filter))      - NOT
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
	if len(children) == 0 {
		return nil, ErrInvalidFilter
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
	// Check for different operators
	if idx := strings.Index(s, ">="); idx > 0 {
		attr := strings.TrimSpace(s[:idx])
		value := s[idx+2:]
		if attr == "" {
			return nil, ErrMissingAttribute
		}
		return NewGreaterOrEqualFilter(attr, []byte(value)), nil
	}

	if idx := strings.Index(s, "<="); idx > 0 {
		attr := strings.TrimSpace(s[:idx])
		value := s[idx+2:]
		if attr == "" {
			return nil, ErrMissingAttribute
		}
		return NewLessOrEqualFilter(attr, []byte(value)), nil
	}

	if idx := strings.Index(s, "~="); idx > 0 {
		attr := strings.TrimSpace(s[:idx])
		value := s[idx+2:]
		if attr == "" {
			return nil, ErrMissingAttribute
		}
		return NewApproxMatchFilter(attr, []byte(value)), nil
	}

	// Equality or substring or presence
	idx := strings.Index(s, "=")
	if idx <= 0 {
		return nil, ErrInvalidFilter
	}

	attr := strings.TrimSpace(s[:idx])
	value := s[idx+1:]

	if attr == "" {
		return nil, ErrMissingAttribute
	}

	// Presence filter: (attr=*)
	if value == "*" {
		return NewPresentFilter(attr), nil
	}

	// Check for substring filter
	if strings.Contains(value, "*") {
		return parseSubstringFilter(attr, value)
	}

	// Simple equality
	return NewEqualityFilter(attr, []byte(value)), nil
}

func parseSubstringFilter(attr, value string) (*Filter, error) {
	parts := strings.Split(value, "*")

	sf := &SubstringFilter{
		Attribute: attr,
	}

	for i, part := range parts {
		if part == "" {
			continue
		}

		if i == 0 {
			// First non-empty part is initial
			sf.Initial = []byte(part)
		} else if i == len(parts)-1 {
			// Last non-empty part is final
			sf.Final = []byte(part)
		} else {
			// Middle parts are "any"
			sf.Any = append(sf.Any, []byte(part))
		}
	}

	// Handle edge cases
	if !strings.HasPrefix(value, "*") && len(parts) > 0 && parts[0] != "" {
		sf.Initial = []byte(parts[0])
	}
	if !strings.HasSuffix(value, "*") && len(parts) > 0 && parts[len(parts)-1] != "" {
		sf.Final = []byte(parts[len(parts)-1])
	}

	return NewSubstringFilter(sf), nil
}
