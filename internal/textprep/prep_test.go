package textprep

import (
	"testing"

	"github.com/KilimcininKorOglu/oba/internal/testutil"
)

// RFC 4518, 2.6.1 to 2.6.3 give these examples.
func TestExamplesOfTheStandard(t *testing.T) {
	value := func(text string) (string, bool) { return Value(text, true) }
	piece := func(position Position) func(string) (string, bool) {
		return func(text string) (string, bool) { return Piece(text, true, position) }
	}
	for _, tt := range []struct {
		name    string
		prepare func(string) (string, bool)
		text    string
		want    string
	}{
		{"value", value, "foo bar  ", " foo  bar "},
		{"value of spaces", value, "   ", "  "},
		{"initial", piece(Initial), "foo bar  ", " foo  bar "},
		{"any", piece(Any), "foo bar  ", "foo  bar "},
		{"final", piece(Final), "foo bar  ", "foo  bar "},
		{"final after spaces", piece(Final), "  bar", " bar "},
		{"any of spaces", piece(Any), "  ", " "},
		{"numeric", Numeric, "  123  456  ", "123456"},
		{"numeric of spaces", Numeric, "   ", ""},
		{"telephone", Telephone, " -123  456 -", "123456"},
		{"telephone of hyphens", Telephone, "---", ""},
		{"telephone with other hyphens", Telephone, "1\u058a2\u20103\u20114\u22125\ufe636\uff0d7", "1234567"},
	} {
		got, ok := tt.prepare(tt.text)
		testutil.Equal(t, tt.name, got, tt.want)
		testutil.Equal(t, tt.name+" can be compared", ok, true)
	}
}

// RFC 4518, 2.2 and 2.3, RFC 3454, B.2 and UAX #15.
func TestValuesThatMatch(t *testing.T) {
	for _, tt := range []struct {
		name  string
		a, b  string
		match bool
	}{
		{"case", "Ayşe ÇELİK", "ayşe çeli\u0307k", true},
		{"dotted and dotless i", "ISPARTA", "ısparta", false},
		{"dotted capital i", "İpek", "ipek", false},
		{"sharp s", "Straße", "STRASSE", true},
		{"composed and decomposed", "\u015fule", "s\u0327ule", true},
		{"order of the marks", "a\u0323\u0302", "a\u0302\u0323", true},
		{"compatibility form", "\ufb01le \uff21", "file a", true},
		{"hangul", "\ud55c\uae00", "\u1112\u1161\u11ab\u1100\u1173\u11af", true},
		{"other spaces", "a\u00a0\u2003b\tc", "a b c", true},
		{"dropped characters", "a\u00adb\u200b\u200d\ufe0fc\x00", "abc", true},
		{"a space with a mark is no space", "a  \u0301b", "a \u0301b", false},
		{"the sign of the lira", "5000 ₺", "5000  ₺", true},
		{"newer characters differ", "5000 ₺", "5000 ₼", false},
		{"an emoji", "Party 🎉", "party  🎉", true},
		{"a newer capital letter", "STRAẞE", "strasse", true},
	} {
		a, okA := Value(tt.a, true)
		b, okB := Value(tt.b, true)
		testutil.Equal(t, tt.name, a == b, tt.match)
		testutil.Equal(t, tt.name+" can be compared", okA && okB, true)
	}
}

func TestCaseCountsWithoutFolding(t *testing.T) {
	for _, text := range []string{"Abc", "Şule", "ẞ"} {
		prepared, ok := Value(text, false)
		testutil.Equal(t, text, prepared, " "+text+" ")
		testutil.Equal(t, text+" can be compared", ok, true)
	}
}

// RFC 4518, 2.4.
func TestProhibitedCharacters(t *testing.T) {
	for _, text := range []string{"a\ufffd", "\ue000", "\U000f0000", "\U0010fffd", "\ufdd0", "\uffff", "\U0001fffe", "\xff", "a\xc4"} {
		for name, prepare := range map[string]func(string) (string, bool){
			"value":     func(text string) (string, bool) { return Value(text, true) },
			"piece":     func(text string) (string, bool) { return Piece(text, false, Any) },
			"numeric":   Numeric,
			"telephone": Telephone,
		} {
			if prepared, ok := prepare(text); ok {
				t.Errorf("%s of %q = %q, want a refusal", name, text, prepared)
			}
		}
	}
}
