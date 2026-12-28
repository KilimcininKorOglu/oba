package filter

import "testing"

// TestMatchSubstringWhenLowercaseChangesLength uses letters whose lowercase form
// has another length: the Kelvin sign has 3 bytes and its lowercase "k" has 1,
// the Turkish "İ" has 2 bytes and its lowercase form has 3.
func TestMatchSubstringWhenLowercaseChangesLength(t *testing.T) {
	tests := []struct {
		name    string
		value   string
		initial string
		any     string
		final   string
		want    bool
	}{
		{"initial longer than the value", "k", "\u212A", "", "", true},
		{"no text left for the end", "k", "\u212A", "", "k", false},
		{"end after a shorter initial", "kemal", "\u212A", "", "emal", true},
		{"middle longer than the rest", "ak", "a", "\u212A", "", true},
		{"end inside the initial", "İ", "İ", "", "\u0307", false},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got := matchSubstring([]byte(tt.value), []byte(tt.initial), [][]byte{[]byte(tt.any)}, []byte(tt.final))
			if got != tt.want {
				t.Errorf("matchSubstring() = %v, want %v", got, tt.want)
			}
		})
	}
}
