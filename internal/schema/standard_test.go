package schema

import (
	"errors"
	"os"
	"slices"
	"strings"
	"testing"
)

// readLines returns the lines of a file without empty lines and comments.
func readLines(t *testing.T, path string) []string {
	t.Helper()
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	var lines []string
	for line := range strings.Lines(string(data)) {
		if line = strings.TrimRight(line, "\r\n"); line != "" && line[0] != '#' {
			lines = append(lines, line)
		}
	}
	return lines
}

// definedOID returns the OID of the definition with the name, or "".
func definedOID(s *Schema, kind, name string) string {
	switch kind {
	case "A":
		if at := s.GetAttributeType(name); at != nil {
			return at.OID
		}
	case "O":
		if oc := s.GetObjectClass(name); oc != nil {
			return oc.OID
		}
	case "M":
		if mr := s.GetMatchingRule(name); mr != nil {
			return mr.OID
		}
	}
	return ""
}

func TestStandardSchemaHasTheRegisteredNames(t *testing.T) {
	s := LoadDefaultSchema()
	for _, line := range readLines(t, "testdata/registered_names.txt") {
		fields := strings.Fields(line)
		if len(fields) != 3 {
			t.Fatalf("wrong line %q", line)
		}
		if oid := definedOID(s, fields[1], fields[0]); oid != fields[2] {
			t.Errorf("OID of %s = %q, want %s", fields[0], oid, fields[2])
		}
	}
}

// checkNames reports a name or an OID that leads to another definition.
func checkNames[T comparable](t *testing.T, definition T, get func(string) T, oid string, names []string) {
	t.Helper()
	for _, name := range append([]string{oid}, names...) {
		if get(name) != definition {
			t.Errorf("%s %v: %s names another definition", oid, names, name)
		}
	}
}

// RFC 4512, 4.1: an OID and a name identify one definition of a kind. A second
// definition with the same OID or name would take the place of the first.
func TestStandardDefinitionsHaveUniqueNames(t *testing.T) {
	s := LoadDefaultSchema()
	for _, at := range s.AttributeTypes {
		checkNames(t, at, s.GetAttributeType, at.OID, at.Names)
	}
	for _, oc := range s.ObjectClasses {
		checkNames(t, oc, s.GetObjectClass, oc.OID, oc.Names)
	}
	for _, mr := range s.MatchingRules {
		checkNames(t, mr, s.GetMatchingRule, mr.OID, mr.Names)
	}
}

// RFC 4512, 4.1.2: an attribute type has a syntax, its own or an inherited one.
func TestStandardAttributeTypesNameOnlyDefinedElements(t *testing.T) {
	s := LoadDefaultSchema()
	for _, at := range s.AttributeTypes {
		if at.Superior != "" && s.GetAttributeType(at.Superior) == nil {
			t.Errorf("%s: the superior %s is undefined", at.Name, at.Superior)
		}
		if s.GetSyntax(at.Syntax) == nil {
			t.Errorf("%s: the syntax %q is undefined", at.Name, at.Syntax)
		}
		for _, rule := range []string{at.Equality, at.Ordering, at.Substring} {
			if rule != "" && s.GetMatchingRule(rule) == nil {
				t.Errorf("%s: the matching rule %s is undefined", at.Name, rule)
			}
		}
	}
	for _, mr := range s.MatchingRules {
		if s.GetSyntax(mr.Syntax) == nil {
			t.Errorf("%s: the syntax %q is undefined", mr.Name, mr.Syntax)
		}
	}
}

func TestStandardObjectClassesNameOnlyDefinedElements(t *testing.T) {
	s := LoadDefaultSchema()
	for _, oc := range s.ObjectClasses {
		for _, superior := range oc.Superiors {
			if s.GetObjectClass(superior) == nil {
				t.Errorf("%s: the superior %s is undefined", oc.Name, superior)
			}
		}
		for _, name := range slices.Concat(oc.Must, oc.May) {
			if s.GetAttributeType(name) == nil {
				t.Errorf("%s: the attribute type %s is undefined", oc.Name, name)
			}
		}
	}
}

// docs/ldap-design.md: an administrator sets the attributes that close an
// account. They are operational, so an entry needs no object class for them.
func TestAccountStateAttributesAreOperational(t *testing.T) {
	s := LoadDefaultSchema()
	for name, syntax := range map[string]string{
		"obaDisabled":          SyntaxBoolean,
		"pwdAccountLockedTime": SyntaxGeneralizedTime,
	} {
		at := s.GetAttributeType(name)
		if at == nil {
			t.Errorf("%s is undefined", name)
			continue
		}
		if !at.IsOperational() || at.IsReadOnly() || !at.IsSingleValued() || at.Syntax != syntax {
			t.Errorf("%s = %+v, want a writable operational type with one value of syntax %s", name, at, syntax)
		}
	}
}

func TestSampleCompanyUsesDefinedNames(t *testing.T) {
	s := LoadDefaultSchema()
	for _, line := range readLines(t, "../../examples/company/company.ldif") {
		name, value, found := strings.Cut(line, ":")
		if !found || line[0] == ' ' || name == "dn" {
			continue
		}
		if s.GetAttributeType(name) == nil {
			t.Errorf("the attribute type %s is undefined", name)
		}
		if class := strings.TrimSpace(value); strings.EqualFold(name, "objectClass") && s.GetObjectClass(class) == nil {
			t.Errorf("the object class %s is undefined", class)
		}
	}
}

// RFC 4512, 4.1: a definition has only the words of its form and extensions,
// which start with X-. A misspelled word must not lose a rule in silence.
func TestDefinitionWithAnUnknownWord(t *testing.T) {
	if _, err := parseAttributeType("( 1.2.3 NAME 'x' SUBSTRINGS caseIgnoreSubstringsMatch )"); !errors.Is(err, ErrInvalidAttributeType) {
		t.Errorf("unknown word = %v, want %v", err, ErrInvalidAttributeType)
	}
	if _, err := parseObjectClass("( 1.2.3 NAME 'x' STRUCTURAL HAS cn )"); !errors.Is(err, ErrInvalidObjectClass) {
		t.Errorf("unknown word = %v, want %v", err, ErrInvalidObjectClass)
	}

	at, err := parseAttributeType("( 1.2.3 NAME 'x' X-ORIGIN ( 'a' 'b' ) SUP name )")
	if err != nil {
		t.Fatalf("extension: %v", err)
	}
	if at.Superior != "name" {
		t.Errorf("superior after an extension = %q, want name", at.Superior)
	}
}
