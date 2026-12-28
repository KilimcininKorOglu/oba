package index

import (
	"bytes"
	"unicode"
)

// Key returns the key of a value in an equality index. Two values that a filter
// takes as equal have the same key, and when a value starts with a text by the
// rules of a substring filter, its key starts with the key of the text. Other
// values can share a key too, so a search must compare the values of the entries.
func Key(value []byte) []byte {
	if len(value) == 0 {
		return nil
	}
	key := bytes.Map(foldRune, value)
	return key[:min(len(key), MaxIndexedSize)]
}

// foldRune returns one letter for all letters that differ only in case. An
// equality filter compares by bytes.EqualFold and a substring filter by
// bytes.ToLower. These differ, for example for the Turkish İ, and the result
// covers both.
func foldRune(r rune) rune {
	r = unicode.ToLower(r)
	folded := r
	for other := unicode.SimpleFold(r); other != r; other = unicode.SimpleFold(other) {
		folded = min(folded, other)
	}
	return folded
}
