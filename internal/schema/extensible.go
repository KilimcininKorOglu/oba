package schema

import (
	"slices"
	"strings"
)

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

var (
	ia5Syntaxes       = []string{"1.3.6.1.4.1.1466.115.121.1.26"}
	listSyntaxes      = []string{"1.3.6.1.4.1.1466.115.121.1.41"}
	numericSyntaxes   = []string{"1.3.6.1.4.1.1466.115.121.1.36"}
	telephoneSyntaxes = []string{"1.3.6.1.4.1.1466.115.121.1.50"}
	timeSyntaxes      = []string{SyntaxGeneralizedTime}
	integerSyntaxes   = []string{SyntaxInteger}
	uuidSyntaxes      = []string{"1.3.6.1.1.16.1"}

	// octetSyntaxes are Octet String and JPEG (RFC 4517, 4.2.27).
	octetSyntaxes = []string{"1.3.6.1.4.1.1466.115.121.1.40", "1.3.6.1.4.1.1466.115.121.1.28"}

	// definitionSyntaxes are the definitions that start with an OID (RFC 4517,
	// 4.2.25).
	definitionSyntaxes = []string{
		"1.3.6.1.4.1.1466.115.121.1.3",  // Attribute Type
		"1.3.6.1.4.1.1466.115.121.1.16", // DIT Content Rule
		"1.3.6.1.4.1.1466.115.121.1.30", // Matching Rule
		"1.3.6.1.4.1.1466.115.121.1.31", // Matching Rule Use
		"1.3.6.1.4.1.1466.115.121.1.35", // Name Form
		"1.3.6.1.4.1.1466.115.121.1.37", // Object Class
		"1.3.6.1.4.1.1466.115.121.1.54", // LDAP Syntax
	}
)

// ruleSyntaxes names for each rule that the server has the syntaxes that it can
// compare (RFC 4517, 4.2).
var ruleSyntaxes = map[string][]string{
	"bitstringmatch":                      {"1.3.6.1.4.1.1466.115.121.1.6"},
	"booleanmatch":                        {"1.3.6.1.4.1.1466.115.121.1.7"},
	"caseexactia5match":                   ia5Syntaxes,
	"caseexactia5substringsmatch":         ia5Syntaxes,
	"caseexactmatch":                      textSyntaxes,
	"caseexactorderingmatch":              textSyntaxes,
	"caseexactsubstringsmatch":            textSyntaxes,
	"caseignoreia5match":                  ia5Syntaxes,
	"caseignoreia5substringsmatch":        ia5Syntaxes,
	"caseignorelistmatch":                 listSyntaxes,
	"caseignorelistsubstringsmatch":       listSyntaxes,
	"caseignorematch":                     textSyntaxes,
	"caseignoreorderingmatch":             textSyntaxes,
	"caseignoresubstringsmatch":           textSyntaxes,
	"distinguishednamematch":              {"1.3.6.1.4.1.1466.115.121.1.12"},
	"generalizedtimematch":                timeSyntaxes,
	"generalizedtimeorderingmatch":        timeSyntaxes,
	"integerfirstcomponentmatch":          {"1.3.6.1.4.1.1466.115.121.1.17"}, // DIT Structure Rule
	"integermatch":                        integerSyntaxes,
	"integerorderingmatch":                integerSyntaxes,
	"numericstringmatch":                  numericSyntaxes,
	"numericstringorderingmatch":          numericSyntaxes,
	"numericstringsubstringsmatch":        numericSyntaxes,
	"objectidentifierfirstcomponentmatch": definitionSyntaxes,
	"objectidentifiermatch":               {"1.3.6.1.4.1.1466.115.121.1.38"},
	"octetstringmatch":                    octetSyntaxes,
	"octetstringorderingmatch":            octetSyntaxes,
	"telephonenumbermatch":                telephoneSyntaxes,
	"telephonenumbersubstringsmatch":      telephoneSyntaxes,
	"uniquemembermatch":                   {"1.3.6.1.4.1.1466.115.121.1.34"},
	"uuidmatch":                           uuidSyntaxes,
	"uuidorderingmatch":                   uuidSyntaxes,
}

// Rule is a matching rule that a client names in a request.
type Rule struct {
	schema *Schema
	name   string // Lowercase
}

// Rule returns the rule with the name or the OID. It returns false for a rule
// that the server does not have.
func (s *Schema) Rule(nameOrOID string) (Rule, bool) {
	known := s.GetMatchingRule(nameOrOID)
	if known == nil {
		return Rule{}, false
	}
	name := strings.ToLower(known.Name)
	_, found := ruleSyntaxes[name]
	return Rule{schema: s, name: name}, found
}

// Suits tells if the rule can compare the values of the type: it fits the syntax,
// or the definition of the type names it.
func (r Rule) Suits(at *AttributeType) bool {
	return slices.Contains(ruleSyntaxes[r.name], at.Syntax) ||
		slices.ContainsFunc([]string{at.Equality, at.Ordering, at.Substring}, func(name string) bool {
			own := r.schema.GetMatchingRule(name)
			return own != nil && strings.EqualFold(own.Name, r.name)
		})
}

// Test prepares the value of a request. The function tells if the comparison form
// of a stored value matches it. An ordering rule matches the values before the
// one of the request, and a substring rule reads a Substring Assertion (RFC 4517,
// 4.2.4 and 3.3.30). Test returns false for a value that the rule cannot read.
func (r Rule) Test(assertion []byte) (Comparison, func(form string) bool, bool) {
	if rule, found := substringRules[r.name]; found {
		return r.substringTest(rule, assertion)
	}
	equality, isOrdering := orderingRules[r.name]
	if !isOrdering {
		equality = r.name
	}
	comparison := Comparison{schema: r.schema, rule: equalityRules[equality]}
	wanted, valid := comparison.Assertion(assertion)
	if isOrdering {
		return comparison, func(form string) bool { return form < wanted }, valid
	}
	return comparison, func(form string) bool { return form == wanted }, valid
}

func (r Rule) substringTest(rule substringRule, assertion []byte) (Comparison, func(form string) bool, bool) {
	comparison := Comparison{schema: r.schema, rule: equalityRules[rule.equality]}
	if !isSubstringAssertion(r.schema, assertion) {
		return comparison, nil, false
	}
	texts := strings.Split(string(assertion), "*")
	last := len(texts) - 1
	middle := make([][]byte, 0, last)
	for _, text := range texts[1:last] {
		middle = append(middle, substringText(text))
	}
	substrings := Substrings{Comparison: comparison, piece: rule.piece}
	pattern, valid := substrings.Pattern(substringText(texts[0]), middle, substringText(texts[last]))
	return comparison, pattern.Matches, valid
}

var substringEscapes = strings.NewReplacer(`\2A`, `*`, `\2a`, `*`, `\5C`, `\`, `\5c`, `\`)

// substringText returns nil for an absent text.
func substringText(text string) []byte {
	if text == "" {
		return nil
	}
	return []byte(substringEscapes.Replace(text))
}
