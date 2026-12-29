package schema

import (
	"errors"
	"fmt"
	"strings"
)

// Parser errors
var (
	ErrInvalidObjectClass   = errors.New("invalid object class definition")
	ErrInvalidAttributeType = errors.New("invalid attribute type definition")
	ErrMissingOID           = errors.New("missing OID in definition")
	ErrUnterminatedString   = errors.New("unterminated quoted string")
	ErrUnterminatedParens   = errors.New("unterminated parentheses")

	errInvalidMatchingRule = errors.New("invalid matching rule definition")
	errInvalidSyntax       = errors.New("invalid syntax definition")
	errInvalidRule         = errors.New("invalid rule definition")
)

// checkOID checks the OID of a definition that parseDefinition read.
func checkOID(err error, invalid error, oid string) error {
	if err == nil && !isNumericOID(oid) {
		return fmt.Errorf("%w: %q is no OID", invalid, oid)
	}
	return err
}

// keyword is a word of a definition, such as NAME or OBSOLETE.
type keyword struct {
	takesValue bool
	apply      func(value string)
}

func textKeyword(target *string) keyword {
	return keyword{takesValue: true, apply: func(value string) { *target = unquote(value) }}
}

func syntaxKeyword(target *string) keyword {
	return keyword{takesValue: true, apply: func(value string) { *target = parseSyntaxOID(value) }}
}

func attributesKeyword(target *[]string) keyword {
	return keyword{takesValue: true, apply: func(value string) { *target = parseAttributeList(value) }}
}

func flagKeyword(target *bool) keyword {
	return keyword{apply: func(string) { *target = true }}
}

// nameKeyword stores all names and uses the first one as the main name.
func nameKeyword(name *string, names *[]string) keyword {
	return keyword{takesValue: true, apply: func(value string) {
		if parsed := parseNames(value); len(parsed) > 0 {
			*name = parsed[0]
			*names = parsed
		}
	}}
}

// keywordFor returns the keyword of the word. RFC 4512, 4.1: a definition can have
// extensions, which start with X- and take a value. Other unknown words are wrong.
func keywordFor(word string, keywords map[string]keyword) (keyword, bool) {
	word = strings.ToUpper(word)
	if strings.HasPrefix(word, "X-") {
		return keyword{takesValue: true, apply: func(string) {}}, true
	}
	found, known := keywords[word]
	return found, known
}

// parseDefinition reads "( OID KEYWORD value ... )", stores the OID and applies
// the keywords. A definition with a wrong form gives the error invalid.
func parseDefinition(s string, invalid error, oid *string, keywords map[string]keyword) error {
	s = strings.TrimSpace(s)
	if len(s) < 2 || s[0] != '(' || s[len(s)-1] != ')' {
		return invalid
	}

	tokens, err := tokenize(strings.TrimSpace(s[1 : len(s)-1]))
	if err != nil {
		return err
	}
	if len(tokens) == 0 {
		return ErrMissingOID
	}
	*oid = tokens[0]
	return applyKeywords(tokens, invalid, keywords)
}

// applyKeywords applies the words after the OID, each of which comes once.
func applyKeywords(tokens []string, invalid error, keywords map[string]keyword) error {
	seen := make(map[string]bool)
	for i := 1; i < len(tokens); i++ {
		word, known := keywordFor(tokens[i], keywords)
		name := strings.ToUpper(tokens[i])
		if !known || seen[name] {
			return fmt.Errorf("%w: %s has the unknown or repeated word %q", invalid, tokens[0], tokens[i])
		}
		seen[name] = true
		value := ""
		if word.takesValue {
			i++
			if i >= len(tokens) {
				return invalid
			}
			value = tokens[i]
		}
		word.apply(value)
	}
	return nil
}

// parseObjectClass parses an LDAP object class definition string.
// Format: ( OID NAME 'name' SUP superior KIND MUST (attr1 $ attr2) MAY (attr3) )
func parseObjectClass(s string) (*ObjectClass, error) {
	oc := &ObjectClass{
		Kind: ObjectClassStructural, // Default kind
		Must: []string{},
		May:  []string{},
	}
	kind := func(k ObjectClassKind) keyword {
		return keyword{apply: func(string) { oc.Kind = k }}
	}

	err := parseDefinition(s, ErrInvalidObjectClass, &oc.OID, map[string]keyword{
		"NAME":       nameKeyword(&oc.Name, &oc.Names),
		"DESC":       textKeyword(&oc.Desc),
		"OBSOLETE":   flagKeyword(&oc.Obsolete),
		"SUP":        attributesKeyword(&oc.Superiors),
		"ABSTRACT":   kind(ObjectClassAbstract),
		"STRUCTURAL": kind(ObjectClassStructural),
		"AUXILIARY":  kind(ObjectClassAuxiliary),
		"MUST":       attributesKeyword(&oc.Must),
		"MAY":        attributesKeyword(&oc.May),
	})
	if err := checkOID(err, ErrInvalidObjectClass, oc.OID); err != nil {
		return nil, err
	}
	return oc, nil
}

// parseAttributeType parses an LDAP attribute type definition string.
// Format: ( OID NAME 'name' SYNTAX syntaxOID SINGLE-VALUE ... )
func parseAttributeType(s string) (*AttributeType, error) {
	at := &AttributeType{Usage: UserApplications} // Default usage
	usageKnown := true

	err := parseDefinition(s, ErrInvalidAttributeType, &at.OID, map[string]keyword{
		"NAME":                 nameKeyword(&at.Name, &at.Names),
		"DESC":                 textKeyword(&at.Desc),
		"OBSOLETE":             flagKeyword(&at.Obsolete),
		"SUP":                  textKeyword(&at.Superior),
		"EQUALITY":             textKeyword(&at.Equality),
		"ORDERING":             textKeyword(&at.Ordering),
		"SUBSTR":               textKeyword(&at.Substring),
		"SYNTAX":               syntaxKeyword(&at.Syntax),
		"SINGLE-VALUE":         flagKeyword(&at.SingleValue),
		"COLLECTIVE":           flagKeyword(&at.Collective),
		"NO-USER-MODIFICATION": flagKeyword(&at.NoUserMod),
		"USAGE": {takesValue: true, apply: func(value string) {
			at.Usage, usageKnown = parseUsage(value)
		}},
	})
	if err := checkOID(err, ErrInvalidAttributeType, at.OID); err != nil {
		return nil, err
	}
	if !usageKnown {
		return nil, fmt.Errorf("%w: %s has an unknown usage", ErrInvalidAttributeType, at.OID)
	}
	return at, nil
}

// tokenizer splits a definition into words. A group in parentheses is one token.
type tokenizer struct {
	tokens  []string
	current strings.Builder
	inQuote bool
	depth   int
}

// tokenize splits a schema definition into tokens, handling quoted strings and parentheses.
func tokenize(s string) ([]string, error) {
	var t tokenizer
	for i := range len(s) {
		t.read(s[i])
		if t.depth < 0 {
			return nil, ErrUnterminatedParens
		}
	}
	if t.inQuote {
		return nil, ErrUnterminatedString
	}
	if t.depth != 0 {
		return nil, ErrUnterminatedParens
	}
	t.endToken()
	return t.tokens, nil
}

func (t *tokenizer) read(ch byte) {
	switch {
	case ch == '\'':
		t.inQuote = !t.inQuote
		t.current.WriteByte(ch)
	case t.inQuote:
		t.current.WriteByte(ch)
	case ch == '(':
		if t.depth > 0 {
			t.current.WriteByte(ch)
		}
		t.depth++
	case ch == ')':
		t.closeGroup()
	case t.depth > 0:
		t.current.WriteByte(ch)
	case strings.IndexByte(" \t\n\r", ch) >= 0:
		t.endToken()
	case ch != '$':
		t.current.WriteByte(ch)
	}
}

// closeGroup reads a closing parenthesis. The outermost one ends the token.
func (t *tokenizer) closeGroup() {
	t.depth--
	if t.depth > 0 {
		t.current.WriteByte(')')
	} else if t.depth == 0 {
		t.endToken()
	}
}

func (t *tokenizer) endToken() {
	if t.current.Len() > 0 {
		t.tokens = append(t.tokens, t.current.String())
		t.current.Reset()
	}
}

// parseNames parses a NAME value which can be a single quoted string or a list.
// Examples: 'cn' or ( 'cn' 'commonName' )
func parseNames(s string) []string {
	s = strings.TrimSpace(s)

	// Check if it's a list (starts with content from parentheses)
	if strings.Contains(s, "'") {
		var names []string
		inQuote := false
		var current strings.Builder

		for i := 0; i < len(s); i++ {
			ch := s[i]
			if ch == '\'' {
				if inQuote {
					if current.Len() > 0 {
						names = append(names, current.String())
						current.Reset()
					}
				}
				inQuote = !inQuote
			} else if inQuote {
				current.WriteByte(ch)
			}
		}
		return names
	}

	// Single unquoted name
	return []string{s}
}

// parseAttributeList parses a list of attribute names.
// Examples: attr1 or ( attr1 $ attr2 $ attr3 )
func parseAttributeList(s string) []string {
	s = strings.TrimSpace(s)

	// Split by $ separator
	parts := strings.Split(s, "$")
	var attrs []string
	for _, part := range parts {
		part = strings.TrimSpace(part)
		part = unquote(part)
		if part != "" {
			attrs = append(attrs, part)
		}
	}
	return attrs
}

// unquote removes surrounding single quotes from a string.
func unquote(s string) string {
	s = strings.TrimSpace(s)
	if len(s) >= 2 && s[0] == '\'' && s[len(s)-1] == '\'' {
		return s[1 : len(s)-1]
	}
	return s
}

// parseSyntaxOID extracts the OID from a syntax specification.
// Handles length constraints like "1.3.6.1.4.1.1466.115.121.1.15{256}"
func parseSyntaxOID(s string) string {
	oid, _, _ := strings.Cut(unquote(s), "{")
	return oid
}

// parseUsage parses an attribute usage value and tells if it is a known one.
func parseUsage(s string) (AttributeUsage, bool) {
	switch strings.ToLower(s) {
	case "userapplications":
		return UserApplications, true
	case "directoryoperation":
		return DirectoryOperation, true
	case "distributedoperation":
		return DistributedOperation, true
	case "dsaoperation":
		return DSAOperation, true
	default:
		return UserApplications, false
	}
}

// parseMatchingRule parses an LDAP matching rule definition string.
// Format: ( OID NAME 'name' SYNTAX syntaxOID )
func parseMatchingRule(s string) (*MatchingRule, error) {
	mr := &MatchingRule{}

	err := parseDefinition(s, errInvalidMatchingRule, &mr.OID, map[string]keyword{
		"NAME":     nameKeyword(&mr.Name, &mr.Names),
		"DESC":     textKeyword(&mr.Description),
		"OBSOLETE": flagKeyword(&mr.Obsolete),
		"SYNTAX":   syntaxKeyword(&mr.Syntax),
	})
	if err != nil {
		return nil, err
	}
	return mr, nil
}

// parseSyntaxDef parses an LDAP syntax definition string.
// Format: ( OID DESC 'description' )
func parseSyntaxDef(s string) (*Syntax, error) {
	syn := &Syntax{}

	err := parseDefinition(s, errInvalidSyntax, &syn.OID, map[string]keyword{
		"DESC": textKeyword(&syn.Description),
	})
	if err != nil {
		return nil, err
	}
	return syn, nil
}
