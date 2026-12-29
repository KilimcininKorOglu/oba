package schema

import (
	"fmt"
	"strings"
	"time"

	"github.com/KilimcininKorOglu/oba/internal/textprep"
)

// The comparison forms of the matching rules of RFC 4517, 4.2 and RFC 4530.

func textForm(foldCase bool) form {
	return func(_ *Schema, value []byte) (string, bool) { return textprep.Value(string(value), foldCase) }
}

func asciiForm(foldCase bool) form {
	return func(_ *Schema, value []byte) (string, bool) {
		prepared, ok := textprep.Value(string(value), foldCase)
		return prepared, ok && ValidateIA5String(value)
	}
}

// listForm prepares each line of a list. The zero byte between them is in no
// prepared text, so no text of a substring filter matches across two lines.
func listForm(_ *Schema, value []byte) (string, bool) {
	lines := strings.Split(string(value), "$")
	for i, text := range lines {
		line, valid := unescapeLine(text)
		prepared, ok := textprep.Value(line, true)
		if !valid || !ok {
			return "", false
		}
		lines[i] = prepared
	}
	return strings.Join(lines, "\x00"), true
}

// unescapeLine reads a line of a postal address (RFC 4517, 3.3.28). Only "$" and
// "\" can be escaped.
func unescapeLine(line string) (string, bool) {
	unescaped := strings.NewReplacer(`\24`, "$", `\5C`, `\`, `\5c`, `\`).Replace(line)
	escapes := strings.Count(line, `\24`) + strings.Count(line, `\5C`) + strings.Count(line, `\5c`)
	return unescaped, strings.Count(line, `\`) == escapes
}

func numericForm(_ *Schema, value []byte) (string, bool) {
	prepared, ok := textprep.Numeric(string(value))
	return prepared, ok && len(value) > 0 && ValidateNumericString(value)
}

func telephoneForm(_ *Schema, value []byte) (string, bool) {
	prepared, ok := textprep.Telephone(string(value))
	return prepared, ok && len(value) > 0 && ValidatePrintableString(value)
}

func octetForm(_ *Schema, value []byte) (string, bool) { return string(value), true }

func booleanForm(_ *Schema, value []byte) (string, bool) {
	return string(value), ValidateBoolean(value)
}

// bitStringForm reads a value such as '0101'B (RFC 4517, 3.3.2).
func bitStringForm(_ *Schema, value []byte) (string, bool) {
	text, quoted := strings.CutPrefix(string(value), "'")
	bits, ended := strings.CutSuffix(text, "'B")
	return bits, quoted && ended && strings.Trim(bits, "01") == ""
}

// uuidForm reads the text form of a UUID (RFC 4530, 2.1).
func uuidForm(_ *Schema, value []byte) (string, bool) {
	text := strings.ToLower(string(value))
	if len(text) != 36 {
		return "", false
	}
	for i := range len(text) {
		isDash := i == 8 || i == 13 || i == 18 || i == 23
		if isDash != (text[i] == '-') || !isDash && !isHex(text[i]) {
			return "", false
		}
	}
	return text, true
}

func isHex(c byte) bool { return isDigit(c) || c >= 'a' && c <= 'f' || c >= 'A' && c <= 'F' }

func isDigit(c byte) bool { return c >= '0' && c <= '9' }

func isDigits(text string) bool {
	return text != "" && strings.Trim(text, "0123456789") == ""
}

// integerForm gives a longer number a greater length before its digits. For a
// negative number each digit is turned around, because -10 is less than -9.
func integerForm(_ *Schema, value []byte) (string, bool) {
	digits, negative := strings.CutPrefix(string(value), "-")
	if !isDigits(digits) || digits[0] == '0' && (negative || digits != "0") {
		return "", false
	}
	form := fmt.Sprintf("%010d%s", len(digits), digits)
	if !negative {
		return "1" + form, true
	}
	return "0" + strings.Map(func(digit rune) rune { return '0' + '9' - digit }, form), true
}

// identifierForm returns the OID for an OID or for a name of a definition. The
// names of object classes, attribute types and matching rules are different.
func identifierForm(s *Schema, value []byte) (string, bool) {
	text := string(value)
	if isNumericOID(text) {
		return text, true
	}
	if class := s.GetObjectClass(text); class != nil {
		return class.OID, class.OID != ""
	}
	if at := s.GetAttributeType(text); at != nil {
		return at.OID, at.OID != ""
	}
	if rule := s.GetMatchingRule(text); rule != nil {
		return rule.OID, rule.OID != ""
	}
	return "", false
}

// isNumericOID checks the form of a numericoid (RFC 4512, 1.4).
func isNumericOID(text string) bool {
	parts := strings.Split(text, ".")
	for _, part := range parts {
		if !isDigits(part) || part[0] == '0' && part != "0" {
			return false
		}
	}
	return len(parts) > 1
}

// firstComponent compares only the first part of a definition, such as the OID in
// "( 2.5.4.3 NAME 'cn' )".
func firstComponent(component form) form {
	return func(s *Schema, value []byte) (string, bool) {
		text, isDefinition := strings.CutPrefix(string(value), "(")
		words := strings.Fields(text)
		if !isDefinition || len(words) == 0 {
			return "", false
		}
		return component(s, []byte(words[0]))
	}
}

const (
	// firstSecond makes the seconds of every time positive, also those of the
	// year 0 in a zone east of Greenwich.
	firstSecond = 62167219200 + 2*24*60*60
	dateLayout  = "20060102150405"
)

// timeForm returns the seconds in UTC and the digits of the fraction (RFC 4517,
// 3.3.13).
func timeForm(_ *Schema, value []byte) (string, bool) {
	text := string(value)
	digits := text[:len(text)-len(strings.TrimLeft(text, "0123456789"))]
	unit, known := map[int]int{10: 3600, 12: 60, 14: 1}[len(digits)]
	if !known {
		return "", false
	}
	seconds, ok := readDate(digits)
	if !ok {
		return "", false
	}
	more, fraction, zone, ok := readFraction(text[len(digits):], unit)
	if !ok {
		return "", false
	}
	offset, ok := readZone(zone)
	return fmt.Sprintf("%012d%s", seconds+int64(more)-int64(offset)+firstSecond, fraction), ok
}

func readDate(digits string) (seconds int64, ok bool) {
	digits += "0000"[:len(dateLayout)-len(digits)]
	leap := int64(0)
	if minute, found := strings.CutSuffix(digits, "60"); found {
		digits, leap = minute+"59", 1
	}
	date, err := time.Parse(dateLayout, digits)
	return date.Unix() + leap, err == nil
}

// readFraction reads the fraction of a unit of so many seconds. It returns the
// full seconds, the digits of the rest without zeros at the end, and the text
// after the fraction.
func readFraction(text string, unit int) (seconds int, digits, after string, ok bool) {
	if text == "" || text[0] != '.' && text[0] != ',' {
		return 0, "", text, true
	}
	after = strings.TrimLeft(text[1:], "0123456789")
	fraction := []byte(text[1 : len(text)-len(after)])
	for i := len(fraction) - 1; i >= 0; i-- {
		seconds += int(fraction[i]-'0') * unit
		fraction[i] = "0123456789"[seconds%10]
		seconds /= 10
	}
	return seconds, strings.TrimRight(string(fraction), "0"), after, len(fraction) > 0
}

// readZone returns the seconds that the zone is before UTC.
func readZone(zone string) (seconds int, ok bool) {
	if zone == "Z" {
		return 0, true
	}
	if len(zone) != 3 && len(zone) != 5 || !isDigits(zone[1:]) {
		return 0, false
	}
	clock, err := time.Parse("1504", zone[1:]+"00"[:5-len(zone)])
	seconds = clock.Hour()*3600 + clock.Minute()*60
	if zone[0] == '-' {
		seconds = -seconds
	}
	return seconds, err == nil && (zone[0] == '-' || zone[0] == '+')
}
