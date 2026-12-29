package textprep

import (
	"slices"
	"strings"
	"sync"
	"unicode/utf8"
)

// The numbers for Hangul (The Unicode Standard, 3.12). A syllable is computed
// from its parts, so the tables do not hold it.
const (
	syllableBase = 0xAC00
	leadBase     = 0x1100
	vowelBase    = 0x1161
	tailBase     = 0x11A7 // One before the first tail: 0 means no tail.
	leadCount    = 19
	vowelCount   = 21
	tailCount    = 28
	syllables    = leadCount * vowelCount * tailCount
)

type lookup struct {
	folded     map[rune]string
	decomposed map[rune]string
	composed   map[[2]rune]rune
}

// tables reads the generated texts at the first use.
var tables = sync.OnceValue(func() *lookup {
	t := &lookup{folded: readMappings(foldings), decomposed: readMappings(decompositions), composed: make(map[[2]rune]rune)}
	characters := []rune(compositions)
	for triple := range slices.Chunk(characters, 3) {
		t.composed[[2]rune{triple[0], triple[1]}] = triple[2]
	}
	return t
})

func readMappings(records string) map[rune]string {
	mappings := make(map[rune]string)
	for record := range strings.SplitSeq(strings.TrimSuffix(records, "\x00"), "\x00") {
		r, size := utf8.DecodeRuneInString(record)
		mappings[r] = record[size:]
	}
	return mappings
}

// normalize returns the text in Unicode Normalization Form KC (UAX #15).
func normalize(text string) string {
	characters := decompose(text)
	orderMarks(characters)
	return string(compose(characters))
}

func decompose(text string) []rune {
	characters := make([]rune, 0, len(text))
	for _, r := range text {
		if syllable := r - syllableBase; syllable >= 0 && syllable < syllables {
			characters = append(characters, leadBase+syllable/(vowelCount*tailCount), vowelBase+syllable/tailCount%vowelCount)
			if tail := syllable % tailCount; tail != 0 {
				characters = append(characters, tailBase+tail)
			}
			continue
		}
		if parts, found := tables().decomposed[r]; found {
			characters = append(characters, []rune(parts)...)
			continue
		}
		characters = append(characters, r)
	}
	return characters
}

// orderMarks puts the marks of each character into the order of their classes.
func orderMarks(characters []rune) {
	byClass := func(a, b rune) int { return int(classOf(classes, a)) - int(classOf(classes, b)) }
	start := 0
	for i, r := range characters {
		if classOf(classes, r) == 0 {
			slices.SortStableFunc(characters[start:i], byClass)
			start = i + 1
		}
	}
	slices.SortStableFunc(characters[start:], byClass)
}

// compose joins each character with the last one of class 0 before it when the
// two form one character and nothing between them prevents it.
func compose(characters []rune) []rune {
	joined := characters[:0]
	starter := -1
	var before uint8 // The class of the last character that stayed after the starter.
	for _, r := range characters {
		class := classOf(classes, r)
		blocked := starter < 0 || starter != len(joined)-1 && before >= class
		if !blocked {
			if pair, found := composePair(joined[starter], r); found {
				joined[starter] = pair
				continue
			}
		}
		if joined = append(joined, r); class == 0 {
			starter = len(joined) - 1
		}
		before = class
	}
	return joined
}

func composePair(first, second rune) (rune, bool) {
	lead, vowel := first-leadBase, second-vowelBase
	if lead >= 0 && lead < leadCount && vowel >= 0 && vowel < vowelCount {
		return syllableBase + (lead*vowelCount+vowel)*tailCount, true
	}
	syllable, tail := first-syllableBase, second-tailBase
	if syllable >= 0 && syllable < syllables && syllable%tailCount == 0 && tail > 0 && tail < tailCount {
		return first + tail, true
	}
	pair, found := tables().composed[[2]rune{first, second}]
	return pair, found
}
