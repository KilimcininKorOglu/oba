package schema

import (
	"slices"
	"strings"
	"time"
	"unicode/utf8"
)

// Syntax is the definition of an LDAP syntax.
type Syntax struct {
	OID         string
	Description string
}

// NewSyntax creates a new Syntax with the given OID and description.
func NewSyntax(oid, description string) *Syntax {
	return &Syntax{OID: oid, Description: description}
}

// OIDs of common syntaxes.
const (
	SyntaxDirectoryString = "1.3.6.1.4.1.1466.115.121.1.15"
	SyntaxDN              = "1.3.6.1.4.1.1466.115.121.1.12"
	SyntaxInteger         = "1.3.6.1.4.1.1466.115.121.1.27"
	SyntaxBoolean         = "1.3.6.1.4.1.1466.115.121.1.7"
	SyntaxGeneralizedTime = "1.3.6.1.4.1.1466.115.121.1.24"
	SyntaxOctetString     = "1.3.6.1.4.1.1466.115.121.1.40"
)

// syntaxCheck tells if a value has the form of a syntax.
type syntaxCheck func(s *Schema, value []byte) bool

// syntaxChecks holds the check of every built-in syntax by its OID. A syntax that
// uses a comparison form accepts exactly the values that have one.
var syntaxChecks = map[string]syntaxCheck{
	// RFC 4517, 3.3
	"1.3.6.1.4.1.1466.115.121.1.3":  isDefinition(parseAttributeType),
	"1.3.6.1.4.1.1466.115.121.1.6":  hasForm(bitStringForm),
	SyntaxBoolean:                   hasForm(booleanForm),
	"1.3.6.1.4.1.1466.115.121.1.11": isCountry,
	SyntaxDN:                        hasForm(nameForm),
	"1.3.6.1.4.1.1466.115.121.1.14": isDeliveryMethod,
	SyntaxDirectoryString:           isDirectoryString,
	"1.3.6.1.4.1.1466.115.121.1.16": isRuleDefinition("AUX", "MUST", "MAY", "NOT"),
	"1.3.6.1.4.1.1466.115.121.1.17": isRuleDefinition("FORM", "SUP"),
	"1.3.6.1.4.1.1466.115.121.1.21": isEnhancedGuide,
	"1.3.6.1.4.1.1466.115.121.1.22": isFaxNumber,
	"1.3.6.1.4.1.1466.115.121.1.23": isAnything,
	SyntaxGeneralizedTime:           hasForm(timeForm),
	"1.3.6.1.4.1.1466.115.121.1.25": isGuide,
	"1.3.6.1.4.1.1466.115.121.1.26": plain(isIA5),
	SyntaxInteger:                   hasForm(integerForm),
	"1.3.6.1.4.1.1466.115.121.1.28": isAnything,
	"1.3.6.1.4.1.1466.115.121.1.30": isDefinition(parseMatchingRule),
	"1.3.6.1.4.1.1466.115.121.1.31": isRuleDefinition("APPLIES"),
	"1.3.6.1.4.1.1466.115.121.1.34": hasForm(uniqueNameForm),
	"1.3.6.1.4.1.1466.115.121.1.35": isRuleDefinition("OC", "MUST", "MAY"),
	"1.3.6.1.4.1.1466.115.121.1.36": plain(isNumeric),
	"1.3.6.1.4.1.1466.115.121.1.37": isDefinition(parseObjectClass),
	"1.3.6.1.4.1.1466.115.121.1.38": hasForm(identifierForm),
	"1.3.6.1.4.1.1466.115.121.1.39": isOtherMailbox,
	SyntaxOctetString:               isAnything,
	"1.3.6.1.4.1.1466.115.121.1.41": isPostalAddress,
	"1.3.6.1.4.1.1466.115.121.1.44": plain(isPrintable),
	"1.3.6.1.4.1.1466.115.121.1.50": plain(isTelephoneNumber),
	"1.3.6.1.4.1.1466.115.121.1.51": isTeletexTerminal,
	"1.3.6.1.4.1.1466.115.121.1.52": isTelexNumber,
	"1.3.6.1.4.1.1466.115.121.1.53": isUTCTime,
	"1.3.6.1.4.1.1466.115.121.1.54": isDefinition(parseSyntaxDef),
	"1.3.6.1.4.1.1466.115.121.1.58": isSubstringAssertion,

	"1.3.6.1.4.1.1466.115.121.1.5":  isAnything,             // RFC 2798
	"1.3.6.1.4.1.1466.115.121.1.45": isSubtreeSpecification, // RFC 3672

	// RFC 4523. The server does not look into certificates. No attribute has one of
	// the assertion syntaxes.
	"1.3.6.1.4.1.1466.115.121.1.8":  isAnything,
	"1.3.6.1.4.1.1466.115.121.1.9":  isAnything,
	"1.3.6.1.4.1.1466.115.121.1.10": isAnything,
	"1.3.6.1.4.1.1466.115.121.1.49": isAnything,
	"1.3.6.1.1.15.1":                isAnything,
	"1.3.6.1.1.15.2":                isAnything,
	"1.3.6.1.1.15.3":                isAnything,
	"1.3.6.1.1.15.4":                isAnything,
	"1.3.6.1.1.15.5":                isAnything,
	"1.3.6.1.1.15.6":                isAnything,
	"1.3.6.1.1.15.7":                isAnything,

	"1.3.6.1.1.16.1":  hasForm(uuidForm), // RFC 4530
	"1.3.6.1.1.1.0.0": isNetgroupTriple,  // RFC 2307
	"1.3.6.1.1.1.0.1": isBootParameter,
}

// HasSyntax tells if the value has the syntax of the attribute type.
func (s *Schema) HasSyntax(at *AttributeType, value []byte) bool {
	check, known := syntaxChecks[at.Syntax]
	return known && check(s, value)
}

func isAnything(*Schema, []byte) bool { return true }

func hasForm(f form) syntaxCheck {
	return func(s *Schema, value []byte) bool {
		_, ok := f(s, value)
		return ok
	}
}

// plain adapts a check that needs no schema.
func plain(check func(text string) bool) syntaxCheck {
	return func(_ *Schema, value []byte) bool { return check(string(value)) }
}

func isDefinition[T any](parse func(string) (T, error)) syntaxCheck {
	return func(_ *Schema, value []byte) bool {
		_, err := parse(string(value))
		return err == nil
	}
}

// isRuleDefinition checks a definition that the server only stores. Each keyword
// takes a value.
func isRuleDefinition(keywords ...string) syntaxCheck {
	return func(_ *Schema, value []byte) bool {
		var oid, ignored string
		var obsolete bool
		known := map[string]keyword{
			"NAME": textKeyword(&ignored), "DESC": textKeyword(&ignored), "OBSOLETE": flagKeyword(&obsolete),
		}
		for _, name := range keywords {
			known[name] = textKeyword(&ignored)
		}
		return parseDefinition(string(value), errInvalidRule, &oid, known) == nil
	}
}

// isIA5 tells if the text has only characters of ASCII. It can be empty.
func isIA5(text string) bool {
	return !strings.ContainsFunc(text, func(r rune) bool { return r > 127 })
}

// isPrintable checks a PrintableString (RFC 4517, 3.2).
func isPrintable(text string) bool {
	return text != "" && !strings.ContainsFunc(text, func(r rune) bool {
		return !isLetterOrDigit(r) && !strings.ContainsRune(" '()+,-./:=?", r)
	})
}

func isLetterOrDigit(r rune) bool {
	return r >= 'A' && r <= 'Z' || r >= 'a' && r <= 'z' || r >= '0' && r <= '9'
}

// isNumeric checks a NumericString (RFC 4517, 3.3.23).
func isNumeric(text string) bool { return text != "" && strings.Trim(text, "0123456789 ") == "" }

// isTelephoneNumber checks a telephone number. E.123 also allows an extension
// with a word before it, so letters are no error, but a number has a digit.
func isTelephoneNumber(text string) bool {
	return isPrintable(text) && strings.ContainsAny(text, "0123456789")
}

func isDirectoryString(_ *Schema, value []byte) bool { return len(value) > 0 && utf8.Valid(value) }

func isCountry(_ *Schema, value []byte) bool { return len(value) == 2 && isPrintable(string(value)) }

// isOneOf tells if the text is one of the words, in any case (RFC 5234, 2.3).
func isOneOf(text string, words ...string) bool {
	return slices.ContainsFunc(words, func(word string) bool { return strings.EqualFold(word, text) })
}

func isDeliveryMethod(_ *Schema, value []byte) bool {
	for method := range strings.SplitSeq(string(value), "$") {
		if !isOneOf(strings.Trim(method, " "), "any", "mhs", "physical", "telex", "teletex",
			"g3fax", "g4fax", "ia5", "videotex", "telephone") {
			return false
		}
	}
	return true
}

func isFaxNumber(_ *Schema, value []byte) bool {
	parts := strings.Split(string(value), "$")
	return isTelephoneNumber(parts[0]) && !slices.ContainsFunc(parts[1:], func(parameter string) bool {
		return !isOneOf(parameter, "twoDimensional", "fineResolution", "unlimitedLength",
			"b4Length", "a3Width", "b4Width", "uncompressed")
	})
}

func isOtherMailbox(_ *Schema, value []byte) bool {
	system, mailbox, found := strings.Cut(string(value), "$")
	return found && isPrintable(system) && isIA5(mailbox)
}

func isPostalAddress(_ *Schema, value []byte) bool {
	for line := range strings.SplitSeq(string(value), "$") {
		if _, ok := unescapeLine(line); !ok || line == "" {
			return false
		}
	}
	return utf8.Valid(value)
}

func isTelexNumber(_ *Schema, value []byte) bool {
	parts := strings.Split(string(value), "$")
	return len(parts) == 3 && isPrintable(parts[0]) && isPrintable(parts[1]) && isPrintable(parts[2])
}

func isTeletexTerminal(_ *Schema, value []byte) bool {
	parts := strings.Split(string(value), "$")
	return isPrintable(parts[0]) && !slices.ContainsFunc(parts[1:], func(parameter string) bool {
		key, text, found := strings.Cut(parameter, ":")
		_, escaped := unescapeLine(text)
		return !found || !escaped || !isOneOf(key, "graphic", "control", "misc", "page", "private")
	})
}

func isUTCTime(_ *Schema, value []byte) bool {
	text := string(value)
	digits := text[:len(text)-len(strings.TrimLeft(text, "0123456789"))]
	layout, known := map[int]string{10: "0601021504", 12: "060102150405"}[len(digits)]
	if !known {
		return false
	}
	if _, err := time.Parse(layout, digits); err != nil {
		return false
	}
	zone := text[len(digits):]
	if zone == "" || zone == "Z" {
		return true
	}
	_, ok := readZone(zone)
	return ok && len(zone) == len("+hhmm")
}

// isSubstringAssertion checks the texts between the asterisks. Only the first and
// the last one can be absent.
func isSubstringAssertion(_ *Schema, value []byte) bool {
	texts := strings.Split(string(value), "*")
	last := len(texts) - 1
	for i, text := range texts {
		escapes := strings.Count(text, `\2A`) + strings.Count(text, `\2a`) + strings.Count(text, `\5C`) + strings.Count(text, `\5c`)
		if strings.Count(text, `\`) != escapes || text == "" && i > 0 && i < last {
			return false
		}
	}
	return last > 0 && utf8.Valid(value)
}

// isSubtreeSpecification checks only that the braces fit, because the server does
// not use subentries.
func isSubtreeSpecification(_ *Schema, value []byte) bool {
	text := string(value)
	depth, quoted := 0, false
	for i, r := range text {
		switch {
		case r == '"':
			quoted = !quoted
		case quoted:
		case r == '{':
			depth++
		case r == '}':
			depth--
		}
		if depth <= 0 && i < len(text)-1 {
			return false
		}
	}
	return text != "" && depth == 0 && !quoted
}

// isNetgroupTriple checks "(host,user,domain)". RFC 2307 gives a grammar without
// dots, but its ASN.1 type is an IA5String, and host names have dots.
func isNetgroupTriple(_ *Schema, value []byte) bool {
	text, opened := strings.CutPrefix(string(value), "(")
	text, closed := strings.CutSuffix(text, ")")
	return opened && closed && isIA5(text) && strings.Count(text, ",") == 2 && !strings.ContainsAny(text, "()")
}

// isBootParameter checks "key=server:path" (RFC 2307, 2.4).
func isBootParameter(_ *Schema, value []byte) bool {
	key, rest, hasKey := strings.Cut(string(value), "=")
	server, path, hasServer := strings.Cut(rest, ":")
	return hasKey && hasServer && key != "" && server != "" && path != "" && isIA5(string(value))
}
