package schema

import (
	"slices"
	"strings"
)

// NamePattern names the entries of an access rule. It is a DN in which "*" stands
// for any name and "uid=*" for any value of uid. A star of a value is written
// "\2a".
type NamePattern struct {
	names []rdnPattern
}

// rdnPattern holds the keys of the parts of a name. A nil one matches any name.
type rdnPattern []partPattern

type partPattern struct {
	key      string // Only "uid=" when anyValue is set
	anyValue bool
}

// ParsePattern reads a pattern. An error wraps ErrDN, and ErrUnknownName when no
// entry can match the pattern with this schema.
func (s *Schema) ParsePattern(text string) (NamePattern, error) {
	if strings.Trim(text, " ") == "" {
		return NamePattern{}, nil
	}
	parts := splitName(text, ',')
	pattern := NamePattern{names: make([]rdnPattern, len(parts))}
	for i, part := range parts {
		var err error
		if pattern.names[i], err = s.parseRDNPattern(part); err != nil {
			return NamePattern{}, err
		}
	}
	return pattern, nil
}

func (s *Schema) parseRDNPattern(text string) (rdnPattern, error) {
	if strings.Trim(text, " ") == "*" {
		return nil, nil
	}
	parts := splitName(text, '+')
	pattern := make(rdnPattern, len(parts))
	for i, part := range parts {
		p, err := readPart(part)
		if err != nil {
			return nil, err
		}
		if at := s.GetAttributeType(p.name); p.text == "*" && at != nil {
			pattern[i] = partPattern{key: strings.ToLower(at.CanonicalName()) + "=", anyValue: true}
			continue
		}
		if _, pattern[i].key, err = s.nameValue(p); err != nil {
			return nil, err
		}
	}
	slices.SortFunc(pattern, func(a, b partPattern) int { return strings.Compare(a.key, b.key) })
	return pattern, nil
}

// CheckPattern checks only the form of a pattern, without a schema.
func CheckPattern(text string) error {
	if strings.Trim(text, " ") == "" {
		return nil
	}
	for _, name := range splitName(text, ',') {
		if strings.Trim(name, " ") == "*" {
			continue
		}
		if err := CheckDN(name); err != nil || strings.Trim(name, " ") == "" {
			return ErrDN
		}
	}
	return nil
}

// Levels returns how many levels the entry is below one that the pattern names,
// or false when it is neither such an entry nor below one.
func (p NamePattern) Levels(entry Key) (int, bool) {
	names := entry.Names()
	levels := len(names) - len(p.names)
	if levels < 0 {
		return 0, false
	}
	return levels, slices.EqualFunc(p.names, names[levels:], rdnPattern.matches)
}

func (p rdnPattern) matches(name string) bool {
	return p == nil || slices.EqualFunc(p, strings.Split(name, "+"), func(pattern partPattern, part string) bool {
		return pattern.key == part || pattern.anyValue && strings.HasPrefix(part, pattern.key)
	})
}
