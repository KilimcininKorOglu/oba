// Package yamltext finds the comments in the lines of the config file and of the
// ACL file.
//
// Both files hold a quoted value without escapes: the text between the outer
// quotes counts as it is and can hold the same quote again. So a quote ends a
// value only when nothing but a comment follows it, or the next item of an
// inline array.
package yamltext

import "strings"

const blanks = " \t\r"

// StripComments removes the comments from all lines. Call it before the
// variables are replaced, because a # in the value of a variable is no comment.
func StripComments(data []byte) []byte {
	lines := strings.Split(string(data), "\n")
	for i, line := range lines {
		lines[i], _ = CutComment(line)
	}
	return []byte(strings.Join(lines, "\n"))
}

// CutComment splits a line before its comment. The comment holds the # and the
// blanks before it, and is empty when the line has none.
func CutComment(line string) (content, comment string) {
	value := valueStart(line)
	for i := 0; i < len(line); {
		if line[i] == '#' && (i == 0 || strings.IndexByte(blanks, line[i-1]) >= 0) {
			content = strings.TrimRight(line[:i], blanks)
			return content, line[len(content):]
		}
		i += max(1, quotedLen(line, i, value), referenceLen(line[i:]))
	}
	return line, ""
}

// valueStart returns the index of the value in "key: value", "- value" or
// "- key: value".
func valueStart(line string) int {
	content := strings.TrimPrefix(strings.TrimLeft(line, blanks), "- ")
	content = strings.TrimLeft(content, blanks)
	if !startsQuoted(content) {
		if _, value, isPair := strings.Cut(content, ":"); isPair {
			content = strings.TrimLeft(value, blanks)
		}
	}
	return len(line) - len(content)
}

// quotedLen returns the length of the quoted text that starts at i, or 0. The
// value of the line starts at value.
func quotedLen(line string, i, value int) int {
	inArray := strings.HasPrefix(line[value:], "[")
	if !startsQuoted(line[i:]) || i != value && (!inArray || !startsItem(line[value:i])) {
		return 0
	}
	for end := i + 1; end < len(line); end++ {
		if line[end] == line[i] && endsValue(line[end+1:], inArray) {
			return end + 1 - i
		}
	}
	return 0
}

func startsQuoted(text string) bool {
	return text != "" && (text[0] == '"' || text[0] == '\'')
}

// startsItem tells if an item of an inline array starts after the text.
func startsItem(before string) bool {
	before = strings.TrimRight(before, blanks)
	return strings.HasSuffix(before, "[") || strings.HasSuffix(before, ",")
}

// endsValue tells if a value can end before the text.
func endsValue(rest string, inArray bool) bool {
	next := strings.TrimLeft(rest, blanks)
	if next == "" {
		return true
	}
	if next[0] == '#' {
		return len(next) < len(rest)
	}
	return inArray && (next[0] == ',' || next[0] == ']')
}

// referenceLen returns the length of the ${VAR:-default} at the start of the
// text, or 0.
func referenceLen(text string) int {
	if !strings.HasPrefix(text, "${") {
		return 0
	}
	return strings.IndexByte(text, '}') + 1
}
