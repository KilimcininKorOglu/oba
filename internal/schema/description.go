package schema

import (
	"cmp"
	"slices"
	"strings"
)

// Description is an attribute description: a type with options (RFC 4512, 2.5).
type Description struct {
	Type *AttributeType

	options []string // Lowercase, sorted, each one once
	ranges  []string // Language ranges such as "lang-en-" (RFC 3866, 3)
}

const (
	languagePrefix = "lang-"
	privatePrefix  = "x-"
	binaryOption   = "binary"
)

// binarySyntaxes are the syntaxes whose values always travel with the option
// ";binary" (RFC 4523, 2).
var binarySyntaxes = map[string]bool{
	"1.3.6.1.4.1.1466.115.121.1.8":  true, // Certificate
	"1.3.6.1.4.1.1466.115.121.1.9":  true, // Certificate List
	"1.3.6.1.4.1.1466.115.121.1.10": true, // Certificate Pair
	"1.3.6.1.4.1.1466.115.121.1.49": true, // Supported Algorithm
}

// Describe reads an attribute description. The type can have any of its names or
// its OID, in any case. It returns false for a description that the server does
// not recognize: an unknown type or an unknown option.
func (s *Schema) Describe(text string) (Description, bool) {
	base, rest, hasOptions := strings.Cut(text, ";")
	d := Description{Type: s.GetAttributeType(base)}
	if d.Type == nil {
		return Description{}, false
	}
	if !hasOptions {
		return d, true
	}
	for option := range strings.SplitSeq(strings.ToLower(rest), ";") {
		if !d.addOption(option) {
			return Description{}, false
		}
	}
	slices.Sort(d.options)
	d.options = slices.Compact(d.options)
	return d, true
}

// addOption adds an option and tells if the server recognizes it.
func (d *Description) addOption(option string) bool {
	if language, found := strings.CutPrefix(option, languagePrefix); found {
		return d.addLanguage(option, language)
	}
	if name, found := strings.CutPrefix(option, privatePrefix); found {
		d.options = append(d.options, option)
		return name != "" && !strings.ContainsFunc(name, func(r rune) bool { return !isKeyChar(r) })
	}
	// The transfer option is no part of the name (RFC 4522, 3).
	return option == binaryOption && d.isBinary()
}

// addLanguage adds a language tag, or a language range when it ends with "-".
func (d *Description) addLanguage(option, language string) bool {
	tag, isRange := strings.CutSuffix(language, "-")
	if isRange || language == "" {
		d.ranges = append(d.ranges, option)
		return tag == "" && !isRange || isLanguageTag(tag)
	}
	d.options = append(d.options, option)
	return isLanguageTag(tag)
}

// isLanguageTag checks the form of a tag in lowercase (RFC 3866, 2.1).
func isLanguageTag(tag string) bool {
	for i, part := range strings.Split(tag, "-") {
		if len(part) < 1 || len(part) > 8 {
			return false
		}
		for _, r := range part {
			if r == '-' || !isKeyChar(r) || i == 0 && r <= '9' {
				return false
			}
		}
	}
	return true
}

// isKeyChar tells if the lowercase letter can be part of an option.
func isKeyChar(r rune) bool {
	return r >= 'a' && r <= 'z' || r >= '0' && r <= '9' || r == '-'
}

func (d Description) isBinary() bool { return binarySyntaxes[d.Type.Syntax] }

// Key returns the name under which the database stores the attribute: the
// canonical name of the type and the options, in lowercase.
func (d Description) Key() string {
	return strings.ToLower(d.join())
}

// String returns the name that a client gets, in the spelling of the definition.
func (d Description) String() string {
	if d.isBinary() {
		return d.join() + ";" + binaryOption
	}
	return d.join()
}

func (d Description) join() string {
	return strings.Join(append([]string{d.Type.CanonicalName()}, d.options...), ";")
}

// HasOptions tells if the description has a tag or a language range.
func (d Description) HasOptions() bool { return len(d.options)+len(d.ranges) > 0 }

// IsRange tells if the description has a language range. It then stands for many
// attributes, so nothing can be stored under it (RFC 3866, 3).
func (d Description) IsRange() bool { return len(d.ranges) > 0 }

// Covers tells if the other description is the same attribute or a subtype of it:
// its type is the same or a subtype, and it has at least the same options
// (RFC 4512, 2.5.2.1).
func (s *Schema) Covers(d, other Description) bool {
	return s.isKindOf(other.Type, d.Type) && other.hasOptions(d.options) &&
		!slices.ContainsFunc(d.ranges, func(wanted string) bool { return !other.isInRange(wanted) })
}

func (d Description) hasOptions(wanted []string) bool {
	return !slices.ContainsFunc(wanted, func(option string) bool { return !slices.Contains(d.options, option) })
}

func (d Description) isInRange(wanted string) bool {
	return slices.ContainsFunc(d.options, func(option string) bool {
		return strings.HasPrefix(option, wanted) || option+"-" == wanted
	})
}

// isKindOf tells if the type is the wanted type or one of its subtypes.
func (s *Schema) isKindOf(at, wanted *AttributeType) bool {
	for at != nil && at != wanted {
		at = s.GetAttributeType(at.Superior)
	}
	return at != nil
}

// HasSubtypes tells if another type has this one as its superior.
func (s *Schema) HasSubtypes(at *AttributeType) bool {
	for _, other := range s.AttributeTypes {
		if other.Superior != "" && s.GetAttributeType(other.Superior) == at {
			return true
		}
	}
	return false
}

// CanonicalName returns the first name of the definition, or the OID of a type
// without a name.
func (at *AttributeType) CanonicalName() string {
	return cmp.Or(at.Name, at.OID)
}

// AllNames returns each name of the type and its OID.
func (at *AttributeType) AllNames() []string {
	return append([]string{at.OID, at.Name}, at.Names...)
}
