package schema

import (
	"errors"
	"regexp"
	"slices"
	"strings"
	"testing"
)

// These tests check "Definitions" in docs/ldap-design.md.

const badgeType = "attributeTypes: ( 1.3.6.1.4.1.99999.1.2 NAME 'badge' " + directoryStringType + " )\n"

func classText(rest string) string {
	return "objectClasses: ( 1.3.6.1.4.1.99999.2.1 NAME 'companyEmployee' " + rest + " )\n"
}

func TestClassGetsMoreAttributes(t *testing.T) {
	stored := mustMerge(t, "", employeeDefinitions)
	more := mustMerge(t, stored, badgeType+classText("SUP top AUXILIARY MAY badge"))
	s := mustBuild(t, more)
	if got := s.Allowed(s.GetObjectClass("companyEmployee")); !slices.Equal(got, []string{"sicilNo", "badge"}) {
		t.Errorf("attributes of the class = %q, want sicilNo and badge", got)
	}
	// The files of the servers come in any order, so an older one takes nothing away.
	if again := mustMerge(t, more, employeeDefinitions); again != more {
		t.Errorf("an older file changed the definitions to %q", again)
	}
	for name, rest := range map[string]string{
		"required attribute": "SUP top AUXILIARY MUST badge MAY sicilNo",
		"other kind":         "SUP top STRUCTURAL MAY ( sicilNo $ badge )",
		"other description":  "DESC 'x' SUP top AUXILIARY MAY ( sicilNo $ badge )",
	} {
		if _, err := Merge([]byte(more), []byte(classText(rest)), changeTime); !errors.Is(err, ErrDefinition) {
			t.Errorf("%s: error = %v, want %v", name, err, ErrDefinition)
		}
	}
}

// Only the lists change. A client reads all other words of the definition.
func TestNewListsKeepTheOtherWords(t *testing.T) {
	const words = "( 1.3.6.1.4.1.99999.2.3 NAME ( 'worker' 'staff' ) DESC 'It MAY ( be $ x )' OBSOLETE SUP top AUXILIARY"
	stored := mustMerge(t, "", badgeType+ownType("NAME 'desk' "+directoryStringType)+"objectClasses: "+words+" MAY badge X-ORIGIN ( 'a' 'b' ) )\n")
	got := mustMerge(t, stored, "objectClasses: "+words+" MAY desk )\n")
	if want := words + " MAY ( badge $ desk ) X-ORIGIN ( 'a' 'b' ) )\n"; !strings.Contains(got, want) {
		t.Errorf("definitions = %q, want %q in it", got, want)
	}
}

func remove(t *testing.T, stored, oid string) string {
	t.Helper()
	left, err := Remove([]byte(stored), oid, changeTime)
	if err != nil {
		t.Fatalf("remove %s: %v", oid, err)
	}
	return string(left)
}

func TestRemovedDefinition(t *testing.T) {
	stored := mustMerge(t, "", employeeDefinitions)
	left := remove(t, stored, "1.3.6.1.4.1.99999.1.1")
	s := mustBuild(t, left)
	if class := s.GetObjectClass("companyEmployee"); s.GetAttributeType("sicilNo") != nil || class == nil || len(class.May) != 0 {
		t.Errorf("class = %+v, want it without the removed sicilNo", class)
	}

	// A client reads the schema again only when the time is later.
	none := mustBuild(t, remove(t, left, "1.3.6.1.4.1.99999.2.1"))
	if before := s.Modified(); none.Modified() <= before || before <= mustBuild(t, stored).Modified() {
		t.Errorf("times = %s, %s, %s, want each one later", mustBuild(t, stored).Modified(), before, none.Modified())
	}
	if len(none.OwnDefinitions()) != 0 {
		t.Errorf("own definitions = %v, want none", none.OwnDefinitions())
	}
}

func TestDefinitionsThatStay(t *testing.T) {
	stored := mustMerge(t, "", employeeDefinitions+badgeType+
		"attributeTypes: ( 1.2.3.1 NAME 'visitorBadge' SUP badge )\nobjectClasses: ( 1.2.3.2 NAME 'manager2' SUP companyEmployee AUXILIARY )\n")
	for name, tt := range map[string]struct {
		oid  string
		want error
	}{
		"standard type":       {"2.5.4.3", ErrNoOwnDefinition},
		"standard class":      {"2.5.6.6", ErrNoOwnDefinition},
		"name":                {"sicilNo", ErrNoOwnDefinition},
		"nothing":             {"", ErrNoOwnDefinition},
		"superior of a type":  {"1.3.6.1.4.1.99999.1.2", ErrInUse},
		"superior of a class": {"1.3.6.1.4.1.99999.2.1", ErrInUse},
	} {
		if _, err := Remove([]byte(stored), tt.oid, changeTime); !errors.Is(err, tt.want) {
			t.Errorf("%s: error = %v, want %v", name, err, tt.want)
		}
	}
}

func fieldSchema(t *testing.T, stored string, field Field) (*Schema, string) {
	t.Helper()
	definitions, err := mustBuild(t, stored).FieldDefinitions(field)
	if err != nil {
		t.Fatalf("field %+v: %v", field, err)
	}
	stored = mustMerge(t, stored, string(definitions))
	return mustBuild(t, stored), stored
}

func TestFields(t *testing.T) {
	person := []string{"objectClass: person", "objectClass: companyEmployee", "cn: Alice", "sn: Smith"}
	stored := ""
	var s *Schema
	for _, tt := range []struct{ name, kind, value, wrong string }{
		{"kanGrubu", "text", "0 Rh+", ""},
		{"kat", "number", "-3", "third"},
		{"girisTarihi", "date", "20260101000000Z", "2026-01-01"},
		{"vardiyali", "boolean", "TRUE", "yes"},
	} {
		s, stored = fieldSchema(t, stored, Field{Name: tt.name, Type: tt.kind, SingleValue: true, Class: "companyEmployee"})
		if _, err := checkEntry(s, append(slices.Clone(person), tt.name+": "+tt.value)...); err != nil {
			t.Errorf("%s: %v", tt.name, err)
		}
		if _, err := checkEntry(s, append(slices.Clone(person), tt.name+": "+tt.wrong)...); err == nil {
			t.Errorf("%s: the value %q is accepted", tt.name, tt.wrong)
		}
		at := s.GetAttributeType(tt.name)
		_, sorts := s.Ordering(at)
		if _, equal := s.Equality(at); !equal || sorts != (tt.kind != "boolean") || !at.SingleValue || FieldType(at.Syntax) != tt.kind {
			t.Errorf("%s = %+v, want the rules of its type", tt.name, at)
		}
	}
	if got := len(s.OwnClasses()); got != 1 {
		t.Errorf("own classes = %d, want one for all fields", got)
	}
}

// ITU-T X.667, clause 7: the number of a UUID follows 2.25. RFC 9562, 5.4: version 4.
func TestFieldGetsItsOwnOID(t *testing.T) {
	form := regexp.MustCompile(`^2\.25\.[1-9][0-9]{30,38}$`)
	seen := map[string]bool{}
	for range 20 {
		s, _ := fieldSchema(t, "", Field{Name: "kat", Type: "number", Class: "place"})
		for _, oid := range []string{s.GetAttributeType("kat").OID, s.GetObjectClass("place").OID} {
			if !form.MatchString(oid) || seen[oid] {
				t.Errorf("OID = %s, want a new one of the form %s", oid, form)
			}
			seen[oid] = true
		}
	}
}

// The name and the class go into the text of a definition.
func TestWrongFields(t *testing.T) {
	stored := mustMerge(t, "", employeeDefinitions)
	s := mustBuild(t, stored)
	for name, field := range map[string]Field{
		"unknown type":             {Name: "x", Type: "photo", Class: "c"},
		"no type":                  {Name: "x", Class: "c"},
		"no name":                  {Type: "text", Class: "c"},
		"no class":                 {Name: "x", Type: "text"},
		"space":                    {Name: "a b", Type: "text", Class: "c"},
		"Turkish letter":           {Name: "şube", Type: "text", Class: "c"},
		"quote in the name":        {Name: "x' USAGE directoryOperation DESC 'y", Type: "text", Class: "c"},
		"line in the name":         {Name: "x\nattributeTypes: ( 1.2.3 NAME 'y' )", Type: "text", Class: "c"},
		"quote in the class":       {Name: "x", Type: "text", Class: "c' STRUCTURAL DESC 'y"},
		"stored name":              {Name: "SicilNo", Type: "number", Class: "companyEmployee"},
		"standard name":            {Name: "mail", Type: "text", Class: "c"},
		"standard class":           {Name: "x", Type: "text", Class: "inetOrgPerson"},
		"one name for both":        {Name: "x", Type: "text", Class: "X"},
		"class with a type's name": {Name: "x", Type: "text", Class: "sicilNo"},
	} {
		definitions, err := s.FieldDefinitions(field)
		if err == nil {
			_, err = Merge([]byte(stored), definitions, changeTime)
		}
		if !errors.Is(err, ErrDefinition) {
			t.Errorf("%s: error = %v, want %v", name, err, ErrDefinition)
		}
	}
}
