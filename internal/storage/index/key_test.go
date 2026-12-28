package index

import (
	"bytes"
	"testing"
	"unicode"
	"unicode/utf8"
)

// A filter compares values with bytes.EqualFold and starts of values with
// bytes.ToLower. checkKeys checks that no match of these is lost in the keys.
func checkKeys(t *testing.T, a, b []byte) {
	t.Helper()
	if bytes.EqualFold(a, b) && !bytes.Equal(Key(a), Key(b)) {
		t.Errorf("%q equals %q, but the keys are %q and %q", a, b, Key(a), Key(b))
	}
	if bytes.HasPrefix(bytes.ToLower(a), bytes.ToLower(b)) && !bytes.HasPrefix(Key(a), Key(b)) {
		t.Errorf("%q starts with %q, but the keys are %q and %q", a, b, Key(a), Key(b))
	}
}

func TestKeyCoversEveryLetter(t *testing.T) {
	for r := rune(0); r <= utf8.MaxRune; r++ {
		letter := []byte(string(r))
		for _, other := range []rune{unicode.ToLower(r), unicode.ToUpper(r), unicode.ToTitle(r), unicode.SimpleFold(r)} {
			checkKeys(t, letter, []byte(string(other)))
			checkKeys(t, []byte(string(other)), letter)
		}
	}
}

// The key of a long value is cut. That must not separate values that match,
// also when the two spellings have different lengths.
func TestKeysOfLongValues(t *testing.T) {
	short, long := bytes.Repeat([]byte("k"), 2*MaxIndexedSize), bytes.Repeat([]byte("\u212A"), 2*MaxIndexedSize)
	checkKeys(t, short, long)
	checkKeys(t, long, short)
	checkKeys(t, append(short, "end"...), long)
	if size := len(Key(short)); size != MaxIndexedSize {
		t.Errorf("the key has %d bytes, want %d", size, MaxIndexedSize)
	}
}

func FuzzKey(f *testing.F) {
	for _, pair := range [][2]string{
		{"Ayse.Celik", "ayse.celik"}, {"İstanbul", "istanbul"}, {"ISPARTA", "ısparta"},
		{"\u212Aemal", "kemal"}, {"\xff\xfe", "\ufffd\ufffd"}, {"a\xc4", "A\xc4\xb0"}, {"ſ", "S"},
	} {
		f.Add([]byte(pair[0]), []byte(pair[1]))
	}
	f.Fuzz(func(t *testing.T, a, b []byte) {
		checkKeys(t, a, b)
		checkKeys(t, bytes.ToUpper(a), a)
		checkKeys(t, append(bytes.ToLower(b), a...), b)
	})
}
