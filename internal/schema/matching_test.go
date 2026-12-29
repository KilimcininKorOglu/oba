package schema

import (
	"slices"
	"strings"
	"testing"

	"github.com/KilimcininKorOglu/oba/internal/testutil"
)

// docs/ldap-design.md, "Values" names the rules that the server does not have.
var missingRules = []string{
	"algorithmidentifiermatch", "certificateexactmatch", "certificatelistexactmatch", "certificatepairexactmatch",
}

func TestEveryRuleOfATypeWorks(t *testing.T) {
	s := Default()
	for name, at := range s.AttributeTypes {
		rule := s.ruleName(at, equalityOf)
		_, found := s.Equality(at)
		testutil.Equal(t, name+" has the rule "+rule, found, rule != "" && !slices.Contains(missingRules, rule))
		_, found = s.Ordering(at)
		testutil.Equal(t, name+" has an ordering rule", found, at.Ordering != "")
		_, found = s.Substrings(at)
		testutil.Equal(t, name+" has a substring rule", found, at.Substring != "")
	}
}

// forms returns the comparison forms of a stored value and of one in a request.
func forms(t *testing.T, attribute, stored, wanted string) (string, string) {
	t.Helper()
	s := Default()
	comparison, found := s.Equality(s.GetAttributeType(attribute))
	testutil.Equal(t, attribute+" has an equality rule", found, true)
	value, ok := comparison.Value([]byte(stored))
	testutil.Equal(t, stored+" is a value of "+attribute, ok, true)
	assertion, ok := comparison.Assertion([]byte(wanted))
	testutil.Equal(t, wanted+" can be compared with "+attribute, ok, true)
	return value, assertion
}

// RFC 4517, 4.2 and RFC 4530, 3.2.
func TestEqualityRules(t *testing.T) {
	for _, tt := range []struct {
		attribute, stored, wanted string
		equal                     bool
	}{
		{"cn", "Alice  Smith ", "alice smith", true},
		{"cn", "AliceSmith", "Alice Smith", false},
		{"labeledURI", "http://example.com/A", "http://example.com/a", false},
		{"labeledURI", "http://example.com/A  b", "http://example.com/A b", true},
		{"mail", "Alice@Example.com", "alice@example.com", true},
		{"homeDirectory", "/home/Alice", "/home/alice", false},
		{"telephoneNumber", "+90 (555) 01-02", "+90(555)0102", true},
		{"telephoneNumber", "+90 555", "+90 556", false},
		{"x121Address", "12 34", "1234", true},
		{"uidNumber", "1000", "1000", true},
		{"uidNumber", "0", "0", true},
		{"obaDisabled", "TRUE", "TRUE", true},
		{"obaDisabled", "TRUE", "FALSE", false},
		{"x500UniqueIdentifier", "'0101'B", "'0101'B", true},
		{"x500UniqueIdentifier", "'0101'B", "'01010'B", false},
		{"entryUUID", "597AE2F6-16A6-1027-98F4-D28B5365DC14", "597ae2f6-16a6-1027-98f4-d28b5365dc14", true},
		{"objectClass", "person", "2.5.6.6", true},
		{"objectClass", "PERSON", "person", true},
		{"objectClass", "person", "top", false},
		{"postalAddress", "1234 Main St.$Anytown", "1234  main st. $anytown", true},
		{"postalAddress", "a$b", "ab", false},
		{"postalAddress", `\241,000$\5CB`, `\241,000$\5cb`, true},
		// The two times of RFC 4517, 3.3.13 and other spellings of one time.
		{"createTimestamp", "199412161032Z", "199412160532-0500", true},
		{"createTimestamp", "20060102150000Z", "2006010215Z", true},
		{"createTimestamp", "20060102153000Z", "2006010215.5Z", true},
		{"createTimestamp", "20060102150030.0Z", "200601021500,5Z", true},
		{"createTimestamp", "20060102000000Z", "20060102023000+0230", true},
		{"createTimestamp", "20060102150000.1Z", "20060102150000Z", false},
		{"createTimestamp", "20060102150000.10Z", "20060102150000.1Z", true},
		{"createTimestamp", "20081231235960Z", "20090101000000Z", true},
		{"attributeTypes", "( 2.5.4.3 NAME 'cn' SUP name )", "cn", true},
		{"attributeTypes", "(2.5.4.4 NAME 'sn' SUP name )", "2.5.4.3", false},
		{"dITStructureRules", "( 2 FORM uddiContactStructureRule )", "2", true},
		{"member", "CN=Alice Smith, OU=Users,dc=example,DC=com", "commonName=alice  smith,2.5.4.11=users,dc=EXAMPLE,dc=com", true},
		{"member", `cn=a\,b+uid=c,dc=x`, `userid=C+cn=A\2cB,dc=x`, true},
		{"member", "cn=a,cn=b", "cn=b,cn=a", false},
		{"member", "cn=#0c0161,dc=x", "cn=A,dc=x", true},
		{"member", "", "", true},
		{"uniqueMember", "cn=a,dc=x#'01'B", "CN=A,dc=x#'01'B", true},
		{"uniqueMember", "cn=a,dc=x#'01'B", "cn=a,dc=x", false},
		{"uniqueMember", "cn=a,dc=x#'01'B", "cn=a,dc=x#'10'B", false},
	} {
		stored, wanted := forms(t, tt.attribute, tt.stored, tt.wanted)
		testutil.Equal(t, tt.attribute+": "+tt.stored+" equals "+tt.wanted, stored == wanted, tt.equal)
	}
}

// RFC 4517, 3.3 and RFC 4514, 3 define the syntaxes.
func TestValuesThatCannotBeCompared(t *testing.T) {
	for attribute, values := range map[string][]string{
		"cn":                   {"\xff", "a\ufffd"},
		"mail":                 {"müdür@example.com"},
		"telephoneNumber":      {"", "+90_555", "٠١"},
		"x121Address":          {"12a", ""},
		"uidNumber":            {"", "abc", "-", "-0", "007", "+1", "1 ", "1.0", "١"},
		"obaDisabled":          {"true", "1", ""},
		"x500UniqueIdentifier": {"0101", "'012'B", "'01'", "'01'b"},
		"entryUUID":            {"597ae2f616a6102798f4d28b5365dc14", "597ae2f6-16a6-1027-98f4-d28b5365dc1g", ""},
		"objectClass":          {"unknownClass", "2.5.06", "2..5", "2", ""},
		"postalAddress":        {`a\b`, `\25`},
		"createTimestamp": {
			"", "20060102150405", "20060230000000Z", "20061301000000Z", "2006010224Z", "20060102150461Z", "200601021504.Z",
			"20060102150405+", "20060102150405+2400", "20060102150405+0160", "20060102150405*01", "20060102150405Z1", "2006Z",
		},
		"attributeTypes": {"2.5.4.3", "(", "( )"},
		"member": {
			"alice", "cn=a,,dc=x", "unknownType=a", "cn;lang-tr=a", "cn=a+cn=b", `cn=a\`, `cn=\zz`, `cn=a"b`, "cn=a;dc=x",
			"cn=#zz", "cn=#0c05", "jpegPhoto=a", "cn=\xff",
		},
	} {
		s := Default()
		comparison, found := s.Equality(s.GetAttributeType(attribute))
		testutil.Equal(t, attribute+" has an equality rule", found, true)
		for _, value := range values {
			if prepared, ok := comparison.Value([]byte(value)); ok {
				t.Errorf("%s: %q has the form %q, want none", attribute, value, prepared)
			}
		}
	}
}

// RFC 4517, 4.2.5, 4.2.17, 4.2.20 and RFC 4530, 3.3.
func TestOrderingRules(t *testing.T) {
	s := Default()
	for attribute, ascending := range map[string][]string{
		"uidNumber":       {"-123456789012345678901234567890", "-100", "-99", "-10", "-9", "-1", "0", "1", "9", "10", "99", "100", "123456789012345678901234567890"},
		"dnQualifier":     {"A", "a b", "ab", "B", "ç"},
		"entryUUID":       {"00000000-0000-0000-0000-000000000009", "00000000-0000-0000-0000-00000000000A", "F0000000-0000-0000-0000-000000000000"},
		"createTimestamp": {"0000010100+0100", "19700101000000Z", "20060102150000Z", "20060102150000.05Z", "20060102150000.5Z", "20060102150001Z", "2006010215-0100", "9999123123Z"},
	} {
		comparison, found := s.Ordering(s.GetAttributeType(attribute))
		testutil.Equal(t, attribute+" has an ordering rule", found, true)
		var prepared []string
		for _, value := range ascending {
			form, ok := comparison.Value([]byte(value))
			testutil.Equal(t, value+" can be compared", ok, true)
			prepared = append(prepared, form)
		}
		if !slices.IsSorted(prepared) || len(slices.Compact(slices.Clone(prepared))) != len(prepared) {
			t.Errorf("%s: the forms of %q are not in this order: %q", attribute, ascending, prepared)
		}
	}
}

// RFC 4517, 4.2.6 to 4.2.30 and RFC 4518, appendix B. The text has the form of a
// filter value.
func TestSubstringRules(t *testing.T) {
	s := Default()
	for _, tt := range []struct {
		attribute, value, filter string
		match                    bool
	}{
		{"cn", "Alice  Smith", "alice*", true},
		{"cn", "Alice  Smith", "*SMITH", true},
		{"cn", "Alice  Smith", "*ice smi*", true},
		{"cn", "Alice  Smith", "alice * smith", true},
		{"cn", "AliceSmith", "alice *", false},
		{"cn", "Alice Smith", "*smith*alice*", false},
		{"cn", "abc", "ab*bc", false},
		{"cn", "aXbXc", "a*x*x*c", true},
		{"cn", "aXc", "a*x*x*c", false},
		{"cn", "Straße", "*SS*", true},
		{"labeledURI", "http://Example.com", "http://e*", false},
		{"labeledURI", "http://Example.com", "http://E*", true},
		{"mail", "Alice@Example.com", "*@example*", true},
		{"telephoneNumber", "+90 555-01 02", "+9055*0102", true},
		{"telephoneNumber", "+90 555-01 02", "*5 50 1*", true},
		{"postalAddress", "Main St.$Ankara", "main*", true},
		{"postalAddress", "Main St.$Ankara", "*ankara", true},
		{"postalAddress", "Main St.$Ankara", "*st.*ank*", true},
		{"postalAddress", "Main St.$Ankara", "*st.ank*", false},
		{"postalAddress", "ab$cd", "*b*c*", true},
	} {
		rule, found := s.Substrings(s.GetAttributeType(tt.attribute))
		testutil.Equal(t, tt.attribute+" has a substring rule", found, true)
		parts := strings.Split(tt.filter, "*")
		var middle [][]byte
		for _, part := range parts[1 : len(parts)-1] {
			middle = append(middle, []byte(part))
		}
		pattern, ok := rule.Pattern(textOrNil(parts[0]), middle, textOrNil(parts[len(parts)-1]))
		testutil.Equal(t, tt.filter+" can be compared", ok, true)
		value, ok := rule.Value([]byte(tt.value))
		testutil.Equal(t, tt.value+" can be compared", ok, true)
		testutil.Equal(t, tt.value+" matches "+tt.filter, pattern.Matches(value), tt.match)
	}
}

// textOrNil returns nil for a part of a filter that is absent.
func textOrNil(text string) []byte {
	if text == "" {
		return nil
	}
	return []byte(text)
}

// RFC 4517, 3.3.30: a part has the characters of the syntax and is not empty.
func TestSubstringsThatCannotBeCompared(t *testing.T) {
	s := Default()
	for attribute, text := range map[string]string{
		"cn": "a\ufffd", "sn": "", "mail": "ü", "telephoneNumber": "_", "postalAddress": "a$b", "x121Address": "a",
	} {
		rule, found := s.Substrings(s.GetAttributeType(attribute))
		testutil.Equal(t, attribute+" has a substring rule", found, true)
		for name, prepare := range map[string]func(wrong []byte) (Pattern, bool){
			"initial": func(wrong []byte) (Pattern, bool) { return rule.Pattern(wrong, nil, nil) },
			"any":     func(wrong []byte) (Pattern, bool) { return rule.Pattern(nil, [][]byte{wrong}, nil) },
			"final":   func(wrong []byte) (Pattern, bool) { return rule.Pattern(nil, nil, wrong) },
		} {
			_, ok := prepare([]byte(text))
			testutil.Equal(t, attribute+": "+name+" can be compared", ok, false)
		}
	}
}

func TestTypesInheritTheirRules(t *testing.T) {
	s := LoadDefaultSchema()
	child := NewAttributeType("1.3.6.1.4.1.99999.1", "childName")
	child.Superior = "labeledURI"
	s.AddAttributeType(child)
	byOID := NewAttributeType("1.3.6.1.4.1.99999.2", "byOID")
	byOID.SetMatchingRules("2.5.13.5", "2.5.13.6", "2.5.13.7")
	s.AddAttributeType(byOID)
	for _, at := range []*AttributeType{child, byOID} {
		comparison, found := s.Equality(at)
		testutil.Equal(t, at.Name+" has an equality rule", found, true)
		upper, okUpper := comparison.Value([]byte("A"))
		lower, okLower := comparison.Value([]byte("a"))
		testutil.Equal(t, at.Name+" is exact", okUpper && okLower && upper != lower, true)
	}
	none := NewAttributeType("1.3.6.1.4.1.99999.3", "none")
	testutil.Equal(t, "a type without a rule", s.HasEquality(none), false)
}
