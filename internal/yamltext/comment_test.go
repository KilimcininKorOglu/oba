package yamltext

import (
	"testing"

	"github.com/KilimcininKorOglu/oba/internal/testutil"
)

// YAML 1.2, 6.6: a comment starts with a # at the start of the line or after a
// blank, and a # inside quotes is text.
func TestCutComment(t *testing.T) {
	for line, comment := range map[string]string{
		"# a line":                          "# a line",
		"  # a line":                        "  # a line",
		"key: value":                        "",
		"key: true  # note":                 "  # note",
		"key: 5\t# note":                    "\t# note",
		"key: # note":                       " # note",
		"key: abc#def":                      "",
		`key: "a # b"`:                      "",
		`key: "a # b" # note "x"`:           ` # note "x"`,
		`key: 'it''s # b' # note`:           " # note",
		`key: it's # don't`:                 " # don't",
		`- "a # b" # note`:                  " # note",
		`- "a: # b" # note`:                 " # note",
		"- https://a.example.com # note":    " # note",
		`- target: "ou=a #1,dc=com" # note`: " # note",
		`key: ["a # b", 'c # d'] # note`:    " # note",
		"key: [a, b] # note":                " # note",
		"key: ${NAME:-a # b} # note":        " # note",
		"key: ${NAME # note":                " # note",
		`key: 'a"b\n'c #d'`:                 "",
		"key: \"value\" # note\r":           " # note\r",
	} {
		content, got := CutComment(line)
		testutil.Equal(t, "comment of "+line, got, comment)
		testutil.Equal(t, "whole line", content+got, line)
	}
}
