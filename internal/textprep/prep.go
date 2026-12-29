// Package textprep prepares texts for a comparison as RFC 4518 defines it. Two
// texts match when their prepared texts are the same bytes, and the byte order of
// prepared texts is the order of their code points.
//
// The package differs from RFC 4518 in one point: it allows characters that are
// newer than Unicode 3.2, such as the Turkish lira sign or an emoji. A value with
// one of them could otherwise never be found.
package textprep

import (
	"slices"
	"strings"
	"unicode/utf8"
)

// Position tells where the text of a substring filter stands in the value.
type Position int

// The positions of RFC 4511, 4.5.1.7.2.
const (
	Initial Position = iota
	Any
	Final
)

// Value prepares a value or the text of an equality or ordering filter
// (RFC 4518, 2.6.1). It returns false for a text that cannot be compared.
func Value(text string, foldCase bool) (string, bool) {
	prepared, ok := prepare(text, foldCase)
	words, _, _ := splitSpaces(prepared)
	if len(words) == 0 {
		return "  ", ok
	}
	return " " + strings.Join(words, "  ") + " ", ok
}

// Piece prepares a text of a substring filter for a search in the result of
// Value (RFC 4518, 2.6.1).
func Piece(text string, foldCase bool, position Position) (string, bool) {
	prepared, ok := prepare(text, foldCase)
	words, before, after := splitSpaces(prepared)
	if len(words) == 0 {
		return " ", ok
	}
	piece := strings.Join(words, "  ")
	if before || position == Initial {
		piece = " " + piece
	}
	if after || position == Final {
		piece += " "
	}
	return piece, ok
}

// Numeric prepares a numeric string, in which spaces do not count (RFC 4518,
// 2.6.2). It serves values and texts of substring filters.
func Numeric(text string) (string, bool) {
	prepared, ok := prepare(text, false)
	return remove(prepared, func(r rune) bool { return r == ' ' }), ok
}

// Telephone prepares a telephone number, in which spaces and hyphens do not
// count (RFC 4518, 2.6.3). It serves values and texts of substring filters.
func Telephone(text string) (string, bool) {
	prepared, ok := prepare(text, true)
	return remove(prepared, func(r rune) bool { return r == ' ' || isHyphen(r) }), ok
}

func isHyphen(r rune) bool {
	switch r {
	case '-', '\u058a', '\u2010', '\u2011', '\u2212', '\ufe63', '\uff0d':
		return true
	}
	return false
}

// prepare does the steps from Transcode to Check bidi. It returns false for a
// text that is no UTF-8 or that has a prohibited character.
func prepare(text string, foldCase bool) (string, bool) {
	if isPlain(text) {
		if foldCase {
			text = strings.ToLower(text)
		}
		return text, true
	}
	if !utf8.ValidString(text) {
		return "", false
	}
	normalized := normalize(mapCharacters(text, foldCase))
	return normalized, !strings.ContainsFunc(normalized, isProhibited)
}

// isPlain tells if the text has only printable ASCII. Then only the case can
// change.
func isPlain(text string) bool {
	for i := range len(text) {
		if text[i] < ' ' || text[i] > '~' {
			return false
		}
	}
	return true
}

// mapCharacters does the step Map (RFC 4518, 2.2).
func mapCharacters(text string, foldCase bool) string {
	var mapped strings.Builder
	for _, r := range text {
		folded, changes := tables().folded[r]
		switch {
		case classOf(dropped, r) != 0:
		case classOf(spaces, r) != 0:
			mapped.WriteByte(' ')
		case foldCase && changes:
			mapped.WriteString(folded)
		default:
			mapped.WriteRune(r)
		}
	}
	return mapped.String()
}

// isProhibited does the step Prohibit (RFC 4518, 2.4) for private characters,
// for noncharacters and for the replacement character. The other prohibited
// characters cannot come here: Map drops them or Normalize replaces them.
func isProhibited(r rune) bool {
	switch {
	case r >= 0xE000 && r <= 0xF8FF, r >= 0xF0000:
		return true
	case r >= 0xFDD0 && r <= 0xFDEF, r&0xFFFE == 0xFFFE:
		return true
	}
	return r == utf8.RuneError
}

// splitSpaces returns the texts between the spaces and tells if there are spaces
// before the first and after the last one. A space with a combining mark is no
// space.
func splitSpaces(text string) (words []string, before, after bool) {
	start := 0
	for i := range len(text) {
		if text[i] != ' ' || isMarked(text[i+1:]) {
			continue
		}
		if i > start {
			words = append(words, text[start:i])
		}
		before = before || i == 0
		after = i == len(text)-1
		start = i + 1
	}
	if start < len(text) {
		words = append(words, text[start:])
	}
	return words, before, after
}

// isMarked tells if the text starts with a combining mark.
func isMarked(text string) bool {
	r, _ := utf8.DecodeRuneInString(text)
	return classOf(marks, r) != 0
}

// remove returns the text without the insignificant characters. One with a
// combining mark is significant.
func remove(text string, insignificant func(rune) bool) string {
	var kept strings.Builder
	for i, r := range text {
		if !insignificant(r) || isMarked(text[i+utf8.RuneLen(r):]) {
			kept.WriteRune(r)
		}
	}
	return kept.String()
}

// runeRange gives all characters from first to last one number.
type runeRange struct {
	first, last rune
	class       uint8
}

// classOf returns the number of the character, or 0 when no range has it.
func classOf(ranges []runeRange, r rune) uint8 {
	i, found := slices.BinarySearchFunc(ranges, r, func(current runeRange, r rune) int {
		if r < current.first {
			return 1
		}
		if r > current.last {
			return -1
		}
		return 0
	})
	if !found {
		return 0
	}
	return ranges[i].class
}
