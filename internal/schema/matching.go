package schema

import (
	"cmp"
	"slices"
	"strings"
	"sync"

	"github.com/KilimcininKorOglu/oba/internal/textprep"
)

// Default returns the built-in schema. All callers share it, so nobody may change
// it.
var Default = sync.OnceValue(LoadDefaultSchema)

// form turns a value into its comparison form. It returns false for a value that
// the rule cannot compare.
type form func(s *Schema, value []byte) (string, bool)

// equalityRule compares values by their forms. The byte order of the forms is
// the order of the values.
type equalityRule struct {
	value     form
	assertion form // The form of a value in a request, nil when it is the same.
	isText    bool // The form is the result of textprep.Value.
}

// equalityRules holds the rules by their lowercase names. The rules that compare
// names of entries need the other rules, so init adds them.
var equalityRules = map[string]equalityRule{
	"bitstringmatch":                      {value: bitStringForm},
	"booleanmatch":                        {value: booleanForm},
	"caseexactia5match":                   {value: asciiForm(false), isText: true},
	"caseexactmatch":                      {value: textForm(false), isText: true},
	"caseignoreia5match":                  {value: asciiForm(true), isText: true},
	"caseignorelistmatch":                 {value: listForm},
	"caseignorematch":                     {value: textForm(true), isText: true},
	"generalizedtimematch":                {value: timeForm},
	"integerfirstcomponentmatch":          {value: firstComponent(integerForm), assertion: integerForm},
	"integermatch":                        {value: integerForm},
	"numericstringmatch":                  {value: numericForm},
	"objectidentifierfirstcomponentmatch": {value: firstComponent(identifierForm), assertion: identifierForm},
	"objectidentifiermatch":               {value: identifierForm},
	"octetstringmatch":                    {value: octetForm},
	"telephonenumbermatch":                {value: telephoneForm},
	"uuidmatch":                           {value: uuidForm},
}

func init() {
	equalityRules["distinguishednamematch"] = equalityRule{value: nameForm}
	equalityRules["uniquemembermatch"] = equalityRule{value: uniqueNameForm}
}

// orderingRules names for each ordering rule the equality rule with its forms.
var orderingRules = map[string]string{
	"caseexactorderingmatch":       "caseexactmatch",
	"caseignoreorderingmatch":      "caseignorematch",
	"generalizedtimeorderingmatch": "generalizedtimematch",
	"integerorderingmatch":         "integermatch",
	"numericstringorderingmatch":   "numericstringmatch",
	"octetstringorderingmatch":     "octetstringmatch",
	"uuidorderingmatch":            "uuidmatch",
}

// substringRule looks for texts in the forms of an equality rule.
type substringRule struct {
	equality string
	piece    func(text []byte, position textprep.Position) (string, bool)
}

var substringRules = map[string]substringRule{
	"caseexactia5substringsmatch":    {"caseexactia5match", asciiPiece(false)},
	"caseexactsubstringsmatch":       {"caseexactmatch", textPiece(false)},
	"caseignoreia5substringsmatch":   {"caseignoreia5match", asciiPiece(true)},
	"caseignorelistsubstringsmatch":  {"caseignorelistmatch", linePiece},
	"caseignoresubstringsmatch":      {"caseignorematch", textPiece(true)},
	"numericstringsubstringsmatch":   {"numericstringmatch", formPiece(numericForm)},
	"telephonenumbersubstringsmatch": {"telephonenumbermatch", formPiece(telephoneForm)},
}

// Comparison compares the values of an attribute type.
type Comparison struct {
	schema *Schema
	rule   equalityRule
}

// Value returns the comparison form of a stored value. It returns false for a
// value that the rule cannot compare.
func (c Comparison) Value(value []byte) (string, bool) { return c.rule.value(c.schema, value) }

// Assertion returns the comparison form of the value of a request.
func (c Comparison) Assertion(value []byte) (string, bool) {
	if c.rule.assertion != nil {
		return c.rule.assertion(c.schema, value)
	}
	return c.Value(value)
}

// Equality returns how to compare two values for equality. It returns false for
// a type without an equality rule and for a rule that the server does not have.
func (s *Schema) Equality(at *AttributeType) (Comparison, bool) {
	rule, found := equalityRules[s.ruleName(at, equalityOf)]
	return Comparison{schema: s, rule: rule}, found
}

// HasEquality tells if the type has an equality rule, also one that the server
// does not have.
func (s *Schema) HasEquality(at *AttributeType) bool { return s.ruleName(at, equalityOf) != "" }

// Ordering returns how to compare the order of two values: the byte order of
// their forms is the order of the values. It returns false for a type without an
// ordering rule.
func (s *Schema) Ordering(at *AttributeType) (Comparison, bool) {
	name := s.ruleName(at, func(at *AttributeType) string { return at.Ordering })
	rule, found := equalityRules[orderingRules[name]]
	return Comparison{schema: s, rule: rule}, found
}

// textSyntaxes are the syntaxes with the values of a text rule: DirectoryString,
// its string types (RFC 4517, 4.2.12) and IA5String.
var textSyntaxes = []string{
	SyntaxDirectoryString,
	"1.3.6.1.4.1.1466.115.121.1.11", // Country String
	"1.3.6.1.4.1.1466.115.121.1.26", // IA5 String
	"1.3.6.1.4.1.1466.115.121.1.36", // Numeric String
	"1.3.6.1.4.1.1466.115.121.1.44", // Printable String
	"1.3.6.1.4.1.1466.115.121.1.50", // Telephone Number
}

// orderedSyntaxes names for each ordering rule the syntaxes that it can compare.
var orderedSyntaxes = map[string][]string{
	"caseexactorderingmatch":       textSyntaxes,
	"caseignoreorderingmatch":      textSyntaxes,
	"generalizedtimeorderingmatch": {SyntaxGeneralizedTime},
	"integerorderingmatch":         {SyntaxInteger},
	"numericstringorderingmatch":   {"1.3.6.1.4.1.1466.115.121.1.36"},
	"octetstringorderingmatch":     {"1.3.6.1.4.1.1466.115.121.1.40"},
	"uuidorderingmatch":            {"1.3.6.1.1.16.1"},
}

// OrderingBy is Ordering with a rule that a client names. It returns false for a
// rule that does not order values or that does not fit the type.
func (s *Schema) OrderingBy(at *AttributeType, ruleNameOrOID string) (Comparison, bool) {
	known := s.GetMatchingRule(ruleNameOrOID)
	if known == nil {
		return Comparison{}, false
	}
	name := strings.ToLower(known.Name)
	rule, found := equalityRules[orderingRules[name]]
	return Comparison{schema: s, rule: rule}, found && slices.Contains(orderedSyntaxes[name], at.Syntax)
}

func equalityOf(at *AttributeType) string { return at.Equality }

// ruleName returns the lowercase name of a matching rule of the type, or "". A
// type inherits the rule of its superior, and it can name the rule by its OID.
func (s *Schema) ruleName(at *AttributeType, rule func(*AttributeType) string) string {
	for ; at != nil; at = s.GetAttributeType(at.Superior) {
		name := rule(at)
		if name == "" {
			continue
		}
		if known := s.GetMatchingRule(name); known != nil {
			name = cmp.Or(known.Name, name)
		}
		return strings.ToLower(name)
	}
	return ""
}

// Substrings looks for texts in the values of an attribute type.
type Substrings struct {
	Comparison

	piece    func(text []byte, position textprep.Position) (string, bool)
	isPrefix bool // The equality rule of the type has the same forms.
}

// Substrings returns how to look for texts in values. It returns false for a type
// without a substring rule.
func (s *Schema) Substrings(at *AttributeType) (Substrings, bool) {
	rule, found := substringRules[s.ruleName(at, func(at *AttributeType) string { return at.Substring })]
	return Substrings{
		Comparison: Comparison{schema: s, rule: equalityRules[rule.equality]},
		piece:      rule.piece,
		isPrefix:   rule.equality == s.ruleName(at, equalityOf),
	}, found
}

// Prefix returns the start of the equality form of each value that starts with
// the text. It returns false when the two rules of the type differ, so that the
// equality forms tell nothing, or when the text cannot be compared.
func (c Substrings) Prefix(initial []byte) (string, bool) {
	if !c.isPrefix || len(initial) == 0 {
		return "", false
	}
	return c.piece(initial, textprep.Initial)
}

// Pattern is the prepared value of a substring filter.
type Pattern struct {
	initial, final string
	any            []string
}

// Pattern prepares the texts of a substring filter. Initial and final are nil
// when they are absent. It returns false when a text cannot be compared, and an
// empty text never can (RFC 4517, 3.3.30).
func (c Substrings) Pattern(initial []byte, middle [][]byte, final []byte) (Pattern, bool) {
	var p Pattern
	complete := true
	prepare := func(text []byte, position textprep.Position) string {
		piece, ok := c.piece(text, position)
		complete = complete && ok && len(text) > 0
		return piece
	}
	if initial != nil {
		p.initial = prepare(initial, textprep.Initial)
	}
	for _, text := range middle {
		p.any = append(p.any, prepare(text, textprep.Any))
	}
	if final != nil {
		p.final = prepare(final, textprep.Final)
	}
	return p, complete
}

// Matches tells if the texts stand in the comparison form of a value, in their
// order and without a common part.
func (p Pattern) Matches(value string) bool {
	rest, found := strings.CutPrefix(value, p.initial)
	if !found {
		return false
	}
	for _, text := range p.any {
		if _, rest, found = strings.Cut(rest, text); !found {
			return false
		}
	}
	return strings.HasSuffix(rest, p.final)
}

func textPiece(foldCase bool) func([]byte, textprep.Position) (string, bool) {
	return func(text []byte, position textprep.Position) (string, bool) {
		return textprep.Piece(string(text), foldCase, position)
	}
}

func asciiPiece(foldCase bool) func([]byte, textprep.Position) (string, bool) {
	return func(text []byte, position textprep.Position) (string, bool) {
		piece, ok := textprep.Piece(string(text), foldCase, position)
		return piece, ok && isIA5(string(text))
	}
}

// linePiece prepares a text that must stand in one line of a list.
func linePiece(text []byte, position textprep.Position) (string, bool) {
	line, ok := unescapeLine(string(text))
	if !ok || strings.Contains(string(text), "$") {
		return "", false
	}
	return textprep.Piece(line, true, position)
}

// formPiece serves rules that prepare a text at each place like a whole value.
func formPiece(prepare form) func([]byte, textprep.Position) (string, bool) {
	return func(text []byte, _ textprep.Position) (string, bool) { return prepare(nil, text) }
}
