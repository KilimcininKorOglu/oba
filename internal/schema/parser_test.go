package schema

import (
	"reflect"
	"testing"

	"github.com/KilimcininKorOglu/oba/internal/testutil"
)

// RFC 4512, 4.1.1: a class can have several superiors.
func TestParseObjectClass(t *testing.T) {
	class, err := parseObjectClass("( 1.2.3 NAME ( 'a' 'b' ) DESC 'x y' OBSOLETE SUP ( top $ person ) STRUCTURAL MUST ( sn $ cn ) MAY description X-ORIGIN 'z' )")
	if err != nil {
		t.Fatal(err)
	}
	want := &ObjectClass{
		OID: "1.2.3", Name: "a", Names: []string{"a", "b"}, Desc: "x y", Obsolete: true,
		Superiors: []string{"top", "person"}, Kind: ObjectClassStructural,
		Must: []string{"sn", "cn"}, May: []string{"description"},
	}
	if !reflect.DeepEqual(class, want) {
		t.Errorf("class = %+v, want %+v", class, want)
	}
}

// RFC 4512, 4.1.2.
func TestParseAttributeType(t *testing.T) {
	at, err := parseAttributeType("( 1.2.3 NAME 'a' DESC 'x' SUP name EQUALITY e ORDERING o SUBSTR s SYNTAX 1.2.3.4{256} SINGLE-VALUE COLLECTIVE NO-USER-MODIFICATION USAGE dSAOperation )")
	if err != nil {
		t.Fatal(err)
	}
	want := &AttributeType{
		OID: "1.2.3", Name: "a", Names: []string{"a"}, Desc: "x", Superior: "name",
		Equality: "e", Ordering: "o", Substring: "s", Syntax: "1.2.3.4",
		SingleValue: true, Collective: true, NoUserMod: true, Usage: DSAOperation,
	}
	if !reflect.DeepEqual(at, want) {
		t.Errorf("type = %+v, want %+v", at, want)
	}
}

// RFC 4512, 4.1.1: without a kind the class is structural.
func TestClassWithoutAKindIsStructural(t *testing.T) {
	class, err := parseObjectClass("( 1.2.3 NAME 'a' )")
	if err != nil {
		t.Fatal(err)
	}
	testutil.Equal(t, "kind", class.Kind, ObjectClassStructural)
}

func TestStandardTypesInheritFromTheirSuperior(t *testing.T) {
	cn := LoadDefaultSchema().GetAttributeType("cn")
	testutil.Equal(t, "superior", cn.Superior, "name")
	testutil.Equal(t, "syntax", cn.Syntax, SyntaxDirectoryString)
	testutil.Equal(t, "equality", cn.Equality, "caseIgnoreMatch")
}
