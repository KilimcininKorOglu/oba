package schema

import (
	"encoding/base64"
	"errors"
	"strings"
	"testing"
)

const (
	directoryStringType = "SYNTAX 1.3.6.1.4.1.1466.115.121.1.15"

	employeeDefinitions = `# The own attributes of the company
dn: cn=schema
objectClass: subschema
cn: schema
attributeTypes: ( 1.3.6.1.4.1.99999.1.1 NAME 'sicilNo' DESC 'Personnel number'
  EQUALITY caseIgnoreMatch SYNTAX 1.3.6.1.4.1.1466.115.121.1.15 SINGLE-VALUE )
objectClasses: ( 1.3.6.1.4.1.99999.2.1 NAME 'companyEmployee' SUP top AUXILIARY MAY sicilNo )
`
)

func mustMerge(t *testing.T, stored, added string) string {
	t.Helper()
	merged, err := Merge([]byte(stored), []byte(added))
	if err != nil {
		t.Fatalf("merge: %v", err)
	}
	return string(merged)
}

func mustBuild(t *testing.T, own string) *Schema {
	t.Helper()
	s, err := WithDefinitions([]byte(own))
	if err != nil {
		t.Fatalf("schema: %v", err)
	}
	return s
}

func TestOwnDefinitionsExtendTheSchema(t *testing.T) {
	stored := mustMerge(t, "", employeeDefinitions)
	s := mustBuild(t, stored)

	person := []string{"objectClass: person", "objectClass: companyEmployee", "cn: Alice", "sn: Smith"}
	if _, err := checkEntry(s, append(person, "sicilNo: 4711")...); err != nil {
		t.Errorf("an own attribute: %v", err)
	}
	if _, err := checkEntry(s, append(person, "sicilNo: 1", "sicilNo: 2")...); !errors.Is(err, ErrSingleValue) {
		t.Errorf("two values = %v, want %v", err, ErrSingleValue)
	}
	if Default().GetAttributeType("sicilNo") != nil {
		t.Error("the own definition changed the standard schema")
	}
	if mustBuild(t, "") != Default() {
		t.Error("without own definitions the schema is not the standard one")
	}
}

func TestOwnDefinitionsInheritFromLaterOnes(t *testing.T) {
	s := mustBuild(t, mustMerge(t, "", `attributeTypes: ( 1.3.6.1.4.1.99999.1.2 NAME 'branchCode' SUP officeCode )
attributeTypes: ( 1.3.6.1.4.1.99999.1.1 NAME 'officeCode' EQUALITY integerMatch SYNTAX 1.3.6.1.4.1.1466.115.121.1.27 )
`))
	at := s.GetAttributeType("branchCode")
	if at.Syntax != SyntaxInteger || at.Equality != "integerMatch" {
		t.Errorf("branchCode = %+v, want the syntax and the rule of officeCode", at)
	}
}

func TestDefinitionsAreMergedOnce(t *testing.T) {
	stored := mustMerge(t, "", employeeDefinitions)
	if again := mustMerge(t, stored, employeeDefinitions); again != stored {
		t.Errorf("the same file changed the stored definitions to %q", again)
	}
	more := "attributeTypes: ( 1.3.6.1.4.1.99999.1.3 NAME 'costCenter' " + directoryStringType + " )\n"
	merged := mustMerge(t, stored, more)
	if merged != stored+more {
		t.Errorf("merged = %q, want the stored definitions and then the new one", merged)
	}
	s := mustBuild(t, merged)
	if s.GetAttributeType("sicilNo") == nil || s.GetAttributeType("costCenter") == nil {
		t.Error("the merged schema lacks a definition")
	}
}

func TestBase64DefinitionIsRead(t *testing.T) {
	text := "( 1.3.6.1.4.1.99999.1.4 NAME 'gorev' DESC 'Görev' " + directoryStringType + " )"
	s := mustBuild(t, mustMerge(t, "", "attributeTypes:: "+base64.StdEncoding.EncodeToString([]byte(text))+"\n"))
	if at := s.GetAttributeType("gorev"); at == nil || at.Desc != "Görev" {
		t.Errorf("type = %+v, want the description Görev", at)
	}
}

func ownType(definition string) string {
	return "attributeTypes: ( 1.3.6.1.4.1.99999.1.9 " + definition + " )\n"
}

func ownClass(definition string) string {
	return "objectClasses: ( 1.3.6.1.4.1.99999.2.9 " + definition + " )\n"
}

func TestWrongDefinitionsAreRefused(t *testing.T) {
	stored := mustMerge(t, "", employeeDefinitions)
	for name, text := range map[string]string{
		"no attribute":                "sicilNo\n",
		"other attribute":             "ldapSyntaxes: ( 1.2.3 DESC 'x' )\n",
		"not UTF-8":                   ownType("NAME 'x' DESC '\xff' " + directoryStringType),
		"wrong base64":                "attributeTypes:: %%%\n",
		"wrong parentheses":           "attributeTypes: ( 1.2.3 NAME 'x' ) ( )\n",
		"no OID":                      "attributeTypes: ( x NAME 'x' " + directoryStringType + " )\n",
		"no name":                     ownType(directoryStringType),
		"wrong name":                  ownType("NAME '1x' " + directoryStringType),
		"name with a space":           ownType("NAME 'a b' " + directoryStringType),
		"unknown word":                ownType("NAME 'x' SYNTAKS 1.2 " + directoryStringType),
		"unknown usage":               ownType("NAME 'x' USAGE nowhere " + directoryStringType),
		"no syntax":                   ownType("NAME 'x'"),
		"unknown syntax":              ownType("NAME 'x' SYNTAX 1.2.3.4"),
		"unknown rule":                ownType("NAME 'x' EQUALITY fuzzyMatch " + directoryStringType),
		"unknown superior":            ownType("NAME 'x' SUP nothing"),
		"own superior":                ownType("NAME 'x' SUP x"),
		"circle of types":             ownType("NAME 'x' SUP y") + "attributeTypes: ( 1.2.3.4 NAME 'y' SUP x )\n",
		"standard name":               ownType("NAME 'mail' " + directoryStringType),
		"standard name in other case": ownType("NAME 'MAIL' " + directoryStringType),
		"name of a class":             ownType("NAME 'person' " + directoryStringType),
		"standard OID":                "attributeTypes: ( 2.5.4.3 NAME 'x' " + directoryStringType + " )\n",
		"stored name":                 ownType("NAME 'sicilNo' " + directoryStringType),
		"changed definition":          "attributeTypes: ( 1.3.6.1.4.1.99999.1.1 NAME 'sicilNo' " + directoryStringType + " )\n",
		"operational":                 ownType("NAME 'x' USAGE directoryOperation " + directoryStringType),
		"read-only":                   ownType("NAME 'x' NO-USER-MODIFICATION " + directoryStringType),
		"collective":                  ownType("NAME 'x' COLLECTIVE " + directoryStringType),
		"second password":             ownType("NAME 'x' SUP userPassword"),
		"password through a type":     ownType("NAME 'x' SUP y") + "attributeTypes: ( 1.2.3.4 NAME 'y' SUP userPassword )\n",
		"class with unknown type":     ownClass("NAME 'x' MUST nothing"),
		"class with unknown superior": ownClass("NAME 'x' SUP nothing"),
		"class below itself":          ownClass("NAME 'x' SUP x"),
		"circle of classes":           ownClass("NAME 'x' SUP y") + "objectClasses: ( 1.2.3.4 NAME 'y' SUP x )\n",
		"auxiliary below structural":  ownClass("NAME 'x' SUP person AUXILIARY"),
		"abstract below structural":   ownClass("NAME 'x' SUP person ABSTRACT"),
		"structural below auxiliary":  ownClass("NAME 'x' SUP dcObject STRUCTURAL"),
	} {
		merged, err := Merge([]byte(stored), []byte(text))
		if err == nil {
			t.Errorf("%s: accepted as %q", name, strings.TrimPrefix(string(merged), stored))
		}
	}
	s := mustBuild(t, stored)
	if s.GetAttributeType("sicilNo") == nil || s.GetAttributeType("x") != nil {
		t.Error("a refused definition changed the stored ones")
	}
}
