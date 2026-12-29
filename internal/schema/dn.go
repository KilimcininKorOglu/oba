package schema

import (
	"encoding/asn1"
	"encoding/hex"
	"fmt"
	"slices"
	"strings"
	"unicode/utf8"
)

// NameKey returns the text that is the same for all spellings of a DN: the
// canonical types in lowercase, the values in the form of their equality rule,
// the parts of a name in alphabetical order, and one form of escapes. It returns
// false for a text that is no DN (RFC 4514, 3), and for a DN with an unknown type
// or with a value that cannot be compared.
func (s *Schema) NameKey(dn string) (string, bool) {
	if strings.Trim(dn, " ") == "" {
		return "", true
	}
	names := splitName(dn, ',')
	for i, name := range names {
		parts := splitName(name, '+')
		for j, part := range parts {
			key, ok := s.partKey(part)
			if !ok {
				return "", false
			}
			parts[j] = key
		}
		if slices.Sort(parts); hasTypeTwice(parts) {
			return "", false
		}
		names[i] = strings.Join(parts, "+")
	}
	return strings.Join(names, ","), true
}

// hasTypeTwice tells if two of the sorted parts have the same type. RFC 4512,
// 2.3.1: a name has each type once.
func hasTypeTwice(parts []string) bool {
	typeOf := func(part string) string { return part[:strings.IndexByte(part, '=')] }
	return len(slices.CompactFunc(slices.Clone(parts), func(a, b string) bool { return typeOf(a) == typeOf(b) })) < len(parts)
}

// partKey returns the key of one type and its value.
func (s *Schema) partKey(part string) (string, bool) {
	name, text, found := strings.Cut(part, "=")
	at := s.GetAttributeType(strings.Trim(name, " "))
	if !found || at == nil {
		return "", false
	}
	value, ok := readNameValue(text)
	comparison, comparable := s.Equality(at)
	if !ok || !comparable {
		return "", false
	}
	key, ok := comparison.Assertion(value)
	if comparison.rule.isText {
		// The spaces that the preparation adds are not needed inside a name.
		key = strings.ReplaceAll(strings.TrimSuffix(strings.TrimPrefix(key, " "), " "), "  ", " ")
	}
	return strings.ToLower(at.CanonicalName()) + "=" + escapeName(key), ok
}

// splitName splits the text at each separator that is not escaped.
func splitName(text string, separator byte) []string {
	var parts []string
	start := 0
	for i := 0; i < len(text); i++ {
		switch text[i] {
		case '\\':
			i++
		case separator:
			parts = append(parts, text[start:i])
			start = i + 1
		}
	}
	return append(parts, text[start:])
}

// readNameValue reads the value of a part of a name. Spaces around it do not
// belong to it.
func readNameValue(text string) ([]byte, bool) {
	text = strings.TrimLeft(text, " ")
	trimmed := strings.TrimRight(text, " ")
	escapes := len(trimmed) - len(strings.TrimRight(trimmed, `\`))
	if escapes%2 == 1 && len(trimmed) < len(text) {
		trimmed += " " // The first space after an open escape belongs to the value.
	}
	if encoded, isHexString := strings.CutPrefix(trimmed, "#"); isHexString {
		return readHexString(encoded)
	}
	return unescapeName(trimmed)
}

// readHexString reads the BER form of a string or of octets.
func readHexString(encoded string) ([]byte, bool) {
	data, err := hex.DecodeString(encoded)
	if err != nil {
		return nil, false
	}
	var value asn1.RawValue
	rest, err := asn1.Unmarshal(data, &value)
	if err != nil || len(rest) > 0 || value.Class != asn1.ClassUniversal || value.IsCompound {
		return nil, false
	}
	switch value.Tag {
	case asn1.TagUTF8String, asn1.TagPrintableString, asn1.TagIA5String, asn1.TagNumericString, asn1.TagOctetString:
		return value.Bytes, true
	}
	return nil, false
}

// unescapeName reads the string form of a value.
func unescapeName(text string) ([]byte, bool) {
	value := make([]byte, 0, len(text))
	for i := 0; i < len(text); i++ {
		c := text[i]
		switch {
		case strings.IndexByte("\"+,;<>\x00", c) >= 0:
			return nil, false
		case c != '\\':
			value = append(value, c)
		case i+1 < len(text) && strings.IndexByte("\\\"+,;<> #=", text[i+1]) >= 0:
			value = append(value, text[i+1])
			i++
		default:
			octet, err := hex.DecodeString(text[i+1 : min(i+3, len(text))])
			if err != nil || len(octet) != 1 {
				return nil, false
			}
			value = append(value, octet[0])
			i += 2
		}
	}
	return value, true
}

// escapeName writes a value with one form of escapes.
func escapeName(value string) string {
	var escaped strings.Builder
	for i := 0; i < len(value); {
		r, size := utf8.DecodeRuneInString(value[i:])
		if r < ' ' || r == 0x7F || r == utf8.RuneError || strings.ContainsRune("\\\"+,;<>#=", r) {
			fmt.Fprintf(&escaped, `\%02x`, value[i])
			i++
			continue
		}
		escaped.WriteString(value[i : i+size])
		i += size
	}
	return escaped.String()
}

func nameForm(s *Schema, value []byte) (string, bool) { return s.NameKey(string(value)) }

// uniqueNameForm reads a DN with an optional bit string after it, such as
// "cn=a#'01'B" (RFC 4517, 3.3.21).
func uniqueNameForm(s *Schema, value []byte) (string, bool) {
	text := string(value)
	if i := strings.LastIndexByte(text, '#'); i >= 0 {
		if bits, ok := bitStringForm(s, value[i+1:]); ok {
			key, ok := s.NameKey(text[:i])
			return key + "#" + bits, ok
		}
	}
	return s.NameKey(text)
}
