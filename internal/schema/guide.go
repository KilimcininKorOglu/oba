package schema

import "strings"

// maxGuideDepth is the deepest nesting of a search guide. The value comes from a
// client, so the nesting must not decide how much stack a check needs.
const maxGuideDepth = 100

// isGuide checks "[class#]criteria" (RFC 4517, 3.3.14).
func isGuide(_ *Schema, value []byte) bool {
	class, criteria, found := strings.Cut(string(value), "#")
	if !found {
		return isCriteria(class)
	}
	return isIdentifier(strings.Trim(class, " ")) && isCriteria(criteria)
}

// isEnhancedGuide checks "class#criteria#subset" (RFC 4517, 3.3.10).
func isEnhancedGuide(_ *Schema, value []byte) bool {
	parts := strings.Split(string(value), "#")
	return len(parts) == 3 && isIdentifier(strings.Trim(parts[0], " ")) && isCriteria(strings.Trim(parts[1], " ")) &&
		isOneOf(strings.Trim(parts[2], " "), "baseobject", "oneLevel", "wholeSubtree")
}

// isIdentifier checks the form of a name or an OID (RFC 4512, 1.4).
func isIdentifier(text string) bool { return isNumericOID(text) || isDescriptor(text) }

// isDescriptor checks the form of a name: a letter, then letters, digits and
// hyphens.
func isDescriptor(text string) bool {
	return text != "" && !isDigit(text[0]) && text[0] != '-' &&
		!strings.ContainsFunc(text, func(r rune) bool { return !isLetterOrDigit(r) && r != '-' })
}

// criteriaReader reads the criteria of a search guide.
type criteriaReader struct {
	rest  string
	depth int
}

func isCriteria(text string) bool {
	r := criteriaReader{rest: text}
	return r.criteria() && r.rest == ""
}

// criteria reads terms with "&" or "|" between them.
func (r *criteriaReader) criteria() bool {
	for r.term() {
		if r.rest == "" || r.rest[0] != '&' && r.rest[0] != '|' {
			return true
		}
		r.rest = r.rest[1:]
	}
	return false
}

func (r *criteriaReader) term() bool {
	r.rest = strings.TrimLeft(r.rest, "!")
	if r.skip("(") {
		r.depth++
		valid := r.depth <= maxGuideDepth && r.criteria() && r.skip(")")
		r.depth--
		return valid
	}
	return r.skip("?true") || r.skip("?false") || r.comparison()
}

// comparison reads "attribute$EQ".
func (r *criteriaReader) comparison() bool {
	name, rest, found := strings.Cut(r.rest, "$")
	if !found || !isIdentifier(name) {
		return false
	}
	r.rest = rest
	return r.skip("EQ") || r.skip("SUBSTR") || r.skip("GE") || r.skip("LE") || r.skip("APPROX")
}

// skip removes the word, in any case, from the start of the rest.
func (r *criteriaReader) skip(word string) bool {
	if len(r.rest) < len(word) || !strings.EqualFold(r.rest[:len(word)], word) {
		return false
	}
	r.rest = r.rest[len(word):]
	return true
}
