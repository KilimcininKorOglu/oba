package filter

import (
	"errors"
	"reflect"
	"testing"

	"github.com/KilimcininKorOglu/oba/internal/testutil"
)

func TestParseSimpleFilters(t *testing.T) {
	tests := map[string]*Filter{
		"(cn=alice)":   NewEqualityFilter("cn", []byte("alice")),
		"cn=alice":     NewEqualityFilter("cn", []byte("alice")),
		"(cn=)":        NewEqualityFilter("cn", []byte{}),
		"(cn=*)":       NewPresentFilter("cn"),
		"(age>=18)":    NewGreaterOrEqualFilter("age", []byte("18")),
		"(age<=18)":    NewLessOrEqualFilter("age", []byte("18")),
		"(cn~=alice)":  NewApproxMatchFilter("cn", []byte("alice")),
		"(cn=a*b*c*d)": NewSubstringFilter(&SubstringFilter{Attribute: "cn", Initial: []byte("a"), Any: [][]byte{[]byte("b"), []byte("c")}, Final: []byte("d")}),
		"(cn=*b*)":     NewSubstringFilter(&SubstringFilter{Attribute: "cn", Any: [][]byte{[]byte("b")}}),
		// RFC 4526, 2.
		"(&)":          NewAndFilter(),
		"(|)":          NewOrFilter(),
		"(!(|))":       NewNotFilter(NewOrFilter()),
		"(&(&)(cn=a))": NewAndFilter(NewAndFilter(), NewEqualityFilter("cn", []byte("a"))),
	}
	for input, want := range tests {
		if got := testutil.Must(Parse(input))(t); !reflect.DeepEqual(got, want) {
			t.Errorf("Parse(%q) = %+v, want %+v", input, got, want)
		}
	}
}

// TestParseOperatorInValue uses values that contain the text of an operator. The
// first equals sign ends the attribute.
func TestParseOperatorInValue(t *testing.T) {
	for _, value := range []string{"a>=b", "a<=b", "a~=b"} {
		got := testutil.Must(Parse("(description=" + value + ")"))(t)
		want := NewEqualityFilter("description", []byte(value))
		if !reflect.DeepEqual(got, want) {
			t.Errorf("value %q: filter = %+v, want %+v", value, got, want)
		}
	}
}

// TestParseEscapedValue uses the escapes of RFC 4515 section 3. The first two
// filters are examples of section 4.
func TestParseEscapedValue(t *testing.T) {
	tests := map[string]*Filter{
		`(o=Parens R Us \28for all your parenthetical needs\29)`: NewEqualityFilter("o", []byte("Parens R Us (for all your parenthetical needs)")),
		`(filename=C:\5cMyFile)`:                                 NewEqualityFilter("filename", []byte(`C:\MyFile`)),
		`(cn=\2a)`:                                               NewEqualityFilter("cn", []byte("*")),
		`(cn=a\2A*)`:                                             NewSubstringFilter(&SubstringFilter{Attribute: "cn", Initial: []byte("a*")}),
	}
	for input, want := range tests {
		if got := testutil.Must(Parse(input))(t); !reflect.DeepEqual(got, want) {
			t.Errorf("Parse(%q) = %+v, want %+v", input, got, want)
		}
	}
}

func TestParseRefusesInvalidFilters(t *testing.T) {
	tests := map[string]error{
		"":                   ErrEmptyFilter,
		"()":                 ErrEmptyFilter,
		"(cn)":               ErrInvalidFilter,
		"(=alice)":           ErrInvalidFilter,
		"(>=5)":              ErrMissingAttribute,
		"(!)":                ErrEmptyFilter,
		"(!(cn=a)(cn=b))":    ErrInvalidFilter,
		"(cn=a)(cn=b)":       ErrInvalidFilter,
		"(cn=a(b)c)":         ErrInvalidFilter,
		"(cn=a\x00b)":        ErrInvalidFilter,
		"(cn=**)":            ErrInvalidFilter,
		"(&(cn=a)cn=b)":      ErrInvalidFilter,
		"(&(cn=a)(cn=b)":     ErrUnbalancedParens,
		`(cn=a\)`:            ErrInvalidFilter,
		`(cn=a\2)`:           ErrInvalidFilter,
		`(cn=a\zz)`:          ErrInvalidFilter,
		`(cn=*a\zz*)`:        ErrInvalidFilter,
		`(&(cn=a)(sn=b\zz))`: ErrInvalidFilter,
	}
	for input, want := range tests {
		if got, err := Parse(input); !errors.Is(err, want) {
			t.Errorf("Parse(%q) = %+v, %v, want the error %v", input, got, err, want)
		}
	}
}
