package radix

import (
	"encoding/hex"
	"strings"
)

// AttributeValue is one attribute value of an RDN.
type AttributeValue struct {
	Type  string // in lowercase
	Value string // without the escapes of the DN
}

// ParseRDN returns the attribute values of an RDN, such as the two of
// "cn=Kurt+l=Redwood". RFC 4514, 2.4: a backslash protects the next character or
// stands before the two hexadecimal digits of a byte.
func ParseRDN(rdn string) ([]AttributeValue, error) {
	var values []AttributeValue
	for _, part := range splitUnescaped(rdn, '+') {
		normalized, err := normalizeRDN(part)
		if err != nil {
			return nil, err
		}
		name, escaped, _ := strings.Cut(normalized, "=")
		value, err := unescapeValue(escaped)
		if err != nil {
			return nil, err
		}
		values = append(values, AttributeValue{Type: name, Value: value})
	}
	return values, nil
}

// splitUnescaped splits s at each separator without a backslash before it.
func splitUnescaped(s string, separator byte) []string {
	var parts []string
	start := 0
	for i := 0; i < len(s); i++ {
		switch s[i] {
		case '\\':
			i++
		case separator:
			parts = append(parts, s[start:i])
			start = i + 1
		}
	}
	return append(parts, s[start:])
}

func unescapeValue(s string) (string, error) {
	var value strings.Builder
	for i := 0; i < len(s); i++ {
		if s[i] != '\\' {
			value.WriteByte(s[i])
			continue
		}
		if i+1 == len(s) {
			return "", ErrInvalidRDN
		}
		if i+2 < len(s) {
			if b, err := hex.DecodeString(s[i+1 : i+3]); err == nil {
				value.Write(b)
				i += 2
				continue
			}
		}
		i++
		value.WriteByte(s[i])
	}
	return value.String(), nil
}
