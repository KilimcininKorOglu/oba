package schema

import (
	"encoding/asn1"
	"encoding/hex"
	"errors"
	"fmt"
	"slices"
	"strings"
	"unicode/utf8"
)

var (
	// ErrDN is returned for a text that is no DN.
	ErrDN = errors.New("schema: invalid DN")

	// ErrUnknownName is the ErrDN of a DN with the right form. The schema does not
	// know one of its types or cannot compare one of its values.
	ErrUnknownName = fmt.Errorf("%w: no entry can have this name", ErrDN)
)

// DN is a distinguished name (RFC 4514). It holds the names from the entry up to
// the top. The zero value names the root of the tree.
type DN struct {
	names []RDN
}

// RDN is the name of an entry below its parent.
type RDN struct {
	Values []NameValue

	written string
	key     string
}

// NameValue is one attribute value that names an entry.
type NameValue struct {
	Type  string // The canonical name in lowercase
	Value string // Without escapes
}

// ParseDN reads a DN. An error wraps ErrDN.
func (s *Schema) ParseDN(text string) (DN, error) {
	if strings.Trim(text, " ") == "" {
		return DN{}, nil
	}
	parts := splitName(text, ',')
	dn := DN{names: make([]RDN, len(parts))}
	for i, part := range parts {
		var err error
		if dn.names[i], err = s.parseRDN(part); err != nil {
			return DN{}, err
		}
	}
	return dn, nil
}

// parseRDN reads a name such as "cn=a+uid=b". RFC 4512, 2.3.1: it has each type
// once.
func (s *Schema) parseRDN(text string) (RDN, error) {
	parts := splitName(text, '+')
	name := RDN{Values: make([]NameValue, len(parts))}
	keys, written := make([]string, len(parts)), make([]string, len(parts))
	for i, part := range parts {
		p, err := readPart(part)
		if err != nil {
			return RDN{}, err
		}
		if name.Values[i], keys[i], err = s.nameValue(p); err != nil {
			return RDN{}, err
		}
		if slices.ContainsFunc(name.Values[:i], func(other NameValue) bool { return other.Type == name.Values[i].Type }) {
			return RDN{}, fmt.Errorf("%w: %q has the type %s twice", ErrDN, text, p.name)
		}
		written[i] = p.name + "=" + p.text
	}
	slices.Sort(keys)
	name.key, name.written = strings.Join(keys, "+"), strings.Join(written, "+")
	return name, nil
}

// namePart is one type and its value as the client wrote them.
type namePart struct {
	name  string
	text  string // The value with its escapes, without the spaces around it
	value []byte
}

// readPart checks only the form.
func readPart(part string) (namePart, error) {
	name, text, found := strings.Cut(part, "=")
	name = strings.Trim(name, " ")
	if !found || !isDescriptor(name) && !isNumericOID(name) {
		return namePart{}, fmt.Errorf("%w: %q has no attribute type", ErrDN, part)
	}
	text = trimNameValue(text)
	value, valid := readNameValue(text)
	if !valid {
		return namePart{}, fmt.Errorf("%w: the value of %q", ErrDN, part)
	}
	return namePart{name: name, text: text, value: value}, nil
}

// nameValue returns the value and its key.
func (s *Schema) nameValue(p namePart) (NameValue, string, error) {
	at := s.GetAttributeType(p.name)
	if at == nil {
		return NameValue{}, "", fmt.Errorf("%w: unknown attribute type %s", ErrUnknownName, p.name)
	}
	comparison, comparable := s.Equality(at)
	if !comparable {
		return NameValue{}, "", fmt.Errorf("%w: values of %s cannot be compared", ErrUnknownName, p.name)
	}
	form, valid := comparison.Assertion(p.value)
	if !valid {
		return NameValue{}, "", fmt.Errorf("%w: wrong value of %s", ErrUnknownName, p.name)
	}
	if comparison.rule.isText {
		// The spaces that the preparation adds are not needed inside a name.
		form = strings.ReplaceAll(strings.TrimSuffix(strings.TrimPrefix(form, " "), " "), "  ", " ")
	}
	name := strings.ToLower(at.CanonicalName())
	return NameValue{Type: name, Value: string(p.value)}, name + "=" + escapeName(form), nil
}

// CheckDN checks only the form of a DN, without a schema.
func CheckDN(text string) error {
	if strings.Trim(text, " ") == "" {
		return nil
	}
	for _, name := range splitName(text, ',') {
		for _, part := range splitName(name, '+') {
			if _, err := readPart(part); err != nil {
				return err
			}
		}
	}
	return nil
}

// String returns the DN as it was written, without the spaces around the types
// and the values.
func (d DN) String() string {
	return joinNames(d.names, func(name RDN) string { return name.written })
}

// Key returns the text that is the same for all spellings of the DN.
func (d DN) Key() Key { return Key(joinNames(d.names, func(name RDN) string { return name.key })) }

func joinNames(names []RDN, text func(RDN) string) string {
	texts := make([]string, len(names))
	for i, name := range names {
		texts[i] = text(name)
	}
	return strings.Join(texts, ",")
}

// Depth returns the number of names.
func (d DN) Depth() int { return len(d.names) }

// Name returns the name of the entry below its parent. The root has none.
func (d DN) Name() RDN {
	if len(d.names) == 0 {
		return RDN{}
	}
	return d.names[0]
}

// Above returns the DN so many levels above d.
func (d DN) Above(levels int) DN { return DN{names: d.names[min(levels, len(d.names)):]} }

// Lowest returns the lowest names of d, without those above them.
func (d DN) Lowest(levels int) DN { return DN{names: d.names[:min(levels, len(d.names))]} }

// Below returns the DN of the entry d below the parent. Both keep their spelling.
func (d DN) Below(parent DN) DN { return DN{names: slices.Concat(d.names, parent.names)} }

// NameKey returns the key of a DN, or false for a text that is no DN.
func (s *Schema) NameKey(dn string) (string, bool) {
	parsed, err := s.ParseDN(dn)
	return string(parsed.Key()), err == nil
}

// Key is the text that is the same for all spellings of a DN: the canonical types
// in lowercase, the values in the form of their equality rule, the parts of a
// name in alphabetical order, and one form of escapes. It is no DN, because the
// form of a number is not the number. So never parse it and never show it. A
// value in it has no plain comma, plus or equals sign.
type Key string

// Names returns the keys of the names, from the entry up to the top.
func (k Key) Names() []string {
	if k == "" {
		return nil
	}
	return strings.Split(string(k), ",")
}

// Parent returns the key of the entry above, or "" at the top.
func (k Key) Parent() Key {
	_, parent, _ := strings.Cut(string(k), ",")
	return Key(parent)
}

// IsWithin tells if k is the entry base or below it. All are below the root.
func (k Key) IsWithin(base Key) bool {
	return base == "" || k == base || strings.HasSuffix(string(k), ","+string(base))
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

// trimNameValue removes the spaces around the value of a part of a name, which do
// not belong to it.
func trimNameValue(text string) string {
	text = strings.TrimLeft(text, " ")
	trimmed := strings.TrimRight(text, " ")
	escapes := len(trimmed) - len(strings.TrimRight(trimmed, `\`))
	if escapes%2 == 1 && len(trimmed) < len(text) {
		trimmed += " " // The first space after an open escape belongs to the value.
	}
	return trimmed
}

func readNameValue(text string) ([]byte, bool) {
	if encoded, isHexString := strings.CutPrefix(text, "#"); isHexString {
		return readHexString(encoded)
	}
	return unescapeName(text)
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
