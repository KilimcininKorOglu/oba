package schema

import (
	"strings"
	"testing"
)

// syntaxValues has values of the syntaxes with this end of the OID. The valid ones
// are mostly the examples of the RFC that defines the syntax.
var syntaxValues = []struct {
	syntax         string
	valid, invalid []string
}{
	{"3", []string{"( 2.5.18.1 NAME 'createTimestamp' EQUALITY generalizedTimeMatch ORDERING generalizedTimeOrderingMatch SYNTAX 1.3.6.1.4.1.1466.115.121.1.24 SINGLE-VALUE NO-USER-MODIFICATION USAGE directoryOperation )"},
		[]string{"", "createTimestamp", "( createTimestamp )", "( 1.2.3 USAGE everywhere )", "( 1.2.3 NAME 'a' NAME 'b' )", "( 1.2.3 NAME 'a' ) ( )"}},
	{"6", []string{"'0101111101'B", "''B"}, []string{"", "0101", "'0102'B", "'01'"}},
	{"7", []string{"TRUE", "FALSE"}, []string{"", "true", "1"}},
	{"11", []string{"US", "AU"}, []string{"", "U", "USA", "U*"}},
	{"12", []string{"", "UID=jsmith,DC=example,DC=net", "OU=Sales+CN=J. Smith,DC=example,DC=net", `CN=John Smith\, III,DC=example,DC=net`, `CN=Before\0dAfter,DC=example,DC=net`, `CN=Lu\C4\8Di\C4\87`},
		[]string{"jsmith", "UID=jsmith,,DC=net", "nobody knows=1", "CN=a;b"}},
	{"14", []string{"telephone $ videotex", "any"}, []string{"", "pigeon", "telephone $"}},
	{"15", []string{"This is a value of Directory String containing #!%#@.", "Çağrı ₺"}, []string{"", "\xff\xfe", "\xc0\xaf", "\xed\xa0\x80"}},
	{"16", []string{"( 2.5.6.4 DESC 'content rule for organization' NOT ( x121Address $ telexNumber ) )"}, []string{"", "( 2.5.6.4 FORM a )"}},
	{"17", []string{"( 2 DESC 'organization structure rule' FORM 2.5.15.3 )"}, []string{"", "( 2 MUST o )"}},
	{"21", []string{"person#(sn$EQ)#oneLevel", "person # !(sn$EQ|cn$SUBSTR)&?true # wholeSubtree"},
		[]string{"", "person#(sn$EQ)", "person#(sn$EQ#oneLevel", "person#sn$EQ#here", "person#sn#oneLevel"}},
	{"22", []string{"+1 512 305 0280", "+1 512 305 0280$fineResolution$a3Width"}, []string{"", "$fineResolution", "+1 512$huge", "abc"}},
	{"24", []string{"199412161032Z", "199412160532-0500", "20260228235959.5Z"},
		[]string{"", "199412161032", "199413161032Z", "20260230120000Z", "yesterday"}},
	{"25", []string{"person#(sn$EQ)", "sn$EQ&cn$APPROX", "?false"}, []string{"", "#sn$EQ", "sn$IS", "sn$EQ&"}},
	{"26", []string{"", "ayse@example.com"}, []string{"ayşe@example.com"}},
	{"27", []string{"1321", "-10", "0", strings.Repeat("9", 40)}, []string{"", "-", "-0", "007", "+1", "12.3", "abc"}},
	{"30", []string{"( 2.5.13.2 NAME 'caseIgnoreMatch' SYNTAX 1.3.6.1.4.1.1466.115.121.1.15 )"}, []string{"", "caseIgnoreMatch"}},
	{"31", []string{"( 2.5.13.16 APPLIES ( givenName $ surname ) )"}, []string{"", "( 2.5.13.16 USES cn )"}},
	{"34", []string{"O=Test,C=GB#'0101'B", "O=Test,C=GB"}, []string{"Test", "Test#'0101'B"}},
	{"35", []string{"( 2.5.15.3 NAME 'orgNameForm' OC organization MUST o )"}, []string{"", "( 2.5.15.3 SUP o )"}},
	{"36", []string{"15 079 672 281", "0"}, []string{"", "15-079", "12a"}},
	{"37", []string{"( 2.5.6.2 NAME 'country' SUP top STRUCTURAL MUST c MAY ( searchGuide $ description ) )"}, []string{"", "( country )"}},
	{"38", []string{"1.2.3.4", "cn", "person"}, []string{"", "nobodyKnows", "1..2", "01.2"}},
	{"39", []string{"MCIMail$jsmith"}, []string{"", "MCIMail", "$jsmith", "M*$jsmith"}},
	{"40", []string{"", "\x00\xff"}, nil},
	{"41", []string{"1234 Main St.$Anytown, CA 12345$USA", `\241,000,000 Sweepstakes$PO Box 1000000$Anytown, CA 12345$USA`},
		[]string{"", "1234 Main St.$$USA", `1234 \ Main St.`, "\xff"}},
	{"44", []string{"This is a PrintableString."}, []string{"", "a@b", "ş"}},
	{"50", []string{"+1 512 315 0280", "+90 212 555 0101 ext. 12"}, []string{"", "abc", "+90*212", "()"}},
	{"51", []string{"terminal", "terminal$graphic:a$misc:"}, []string{"", "terminal$color:a", "terminal$graphic"}},
	{"52", []string{"12345$US$answer"}, []string{"", "12345$US", "12345$$answer"}},
	{"53", []string{"9412161032Z", "941216103200Z", "9412160532-0500", "9412161032"}, []string{"", "9413161032Z", "94121610Z", "9412161032+5"}},
	{"54", []string{"( 1.3.6.1.4.1.1466.115.121.1.58 DESC 'Substring Assertion' )"}, []string{"", "Substring"}},
	{"58", []string{"*", "a*", "*b", `a*b\2A*c\5C`}, []string{"", "abc", "a**b", `a\b*`}},
	{"45", []string{"{}", `{ base "ou=people" }`}, []string{"", "ou=people", "{", "{}}", "{} {}"}},
	{"1.3.6.1.1.16.1", []string{"597ae2f6-16a6-1027-98f4-d28b5365dc14"}, []string{"", "597ae2f6", "597ae2f6-16a6-1027-98f4-d28b5365dc1x"}},
	{"1.3.6.1.1.1.0.0", []string{"(host.example.com,alice,example.com)", "(,,)", "(-,alice,-)"}, []string{"", "host,alice,dom", "(host,alice)", "((a),b,c)"}},
	{"1.3.6.1.1.1.0.1", []string{"root=fs1:/export/root"}, []string{"", "root=fs1", "root", "=fs1:/x"}},
}

// typeOfSyntax returns an attribute type with the syntax.
func typeOfSyntax(syntax string) *AttributeType {
	if !strings.Contains(syntax, ".") {
		syntax = "1.3.6.1.4.1.1466.115.121.1." + syntax
	}
	at := NewAttributeType("1.3.6.1.4.1.99999.1", "sample")
	at.Syntax = syntax
	return at
}

func TestValuesOfTheSyntaxes(t *testing.T) {
	s := LoadDefaultSchema()
	for _, tt := range syntaxValues {
		at := typeOfSyntax(tt.syntax)
		for _, value := range tt.valid {
			if !s.HasSyntax(at, []byte(value)) {
				t.Errorf("syntax %s refuses %q", tt.syntax, value)
			}
		}
		for _, value := range tt.invalid {
			if s.HasSyntax(at, []byte(value)) {
				t.Errorf("syntax %s accepts %q", tt.syntax, value)
			}
		}
	}
}

// A syntax without a check would refuse or accept every value in silence.
func TestEveryStandardSyntaxHasACheck(t *testing.T) {
	s := LoadDefaultSchema()
	for oid := range s.Syntaxes {
		if syntaxChecks[oid] == nil {
			t.Errorf("syntax %s has no check", oid)
		}
	}
	for oid := range syntaxChecks {
		if s.GetSyntax(oid) == nil {
			t.Errorf("the check of %s has no syntax", oid)
		}
	}
}

// The value comes from a client, so its nesting must not use the stack up.
func TestDeepGuideIsRefused(t *testing.T) {
	const depth = 1_000_000
	value := strings.Repeat("(", depth) + "sn$EQ" + strings.Repeat(")", depth)
	if LoadDefaultSchema().HasSyntax(typeOfSyntax("25"), []byte(value)) {
		t.Error("a guide with a million levels is accepted")
	}
}
