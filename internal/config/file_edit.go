package config

import (
	"errors"
	"fmt"
	"os"
	"reflect"
	"slices"
	"strings"

	"github.com/KilimcininKorOglu/oba/internal/fsutil"
)

// ErrNotSaved reports a change that is active but not in the config file, so
// the next start of the server loses it.
var ErrNotSaved = errors.New("the change is active but not saved to the config file")

var errValueNotStorable = errors.New("the config file cannot hold the value")

// sectionPaths holds the keys that lead to a section in the config file.
var sectionPaths = map[string][]string{
	"logging":                 {"logging"},
	"server":                  {"server"},
	"security.ratelimit":      {"security", "rateLimit"},
	"security.passwordpolicy": {"security", "passwordPolicy"},
	"rest":                    {"rest"},
}

// saveSettings changes settings in the config file at path. It writes only the
// lines of the values that change makes different, so comments and ${VAR}
// references stay.
func saveSettings(path string, change func(*Config) (*Config, error)) error {
	text, err := os.ReadFile(path) // #nosec G304 -- path is the --config flag of the operator
	if err != nil {
		return err
	}
	before, err := ParseConfig(text)
	if err != nil {
		return err
	}
	want, err := change(before)
	if err != nil {
		return err
	}

	lines := strings.Split(strings.TrimRight(string(text), "\n"), "\n")
	for section, settings := range sectionSettings {
		for key, s := range settings {
			if s.get(before) != s.get(want) {
				lines = setValue(lines, append(slices.Clone(sectionPaths[section]), key), s.yaml(want))
			}
		}
	}
	edited := []byte(strings.Join(lines, "\n") + "\n")

	// A line break or a ${VAR} in a value would change other settings.
	if got, err := ParseConfig(edited); err != nil || !reflect.DeepEqual(got, want) {
		return errors.Join(errValueNotStorable, err)
	}
	return fsutil.WriteFile(path, edited)
}

// setValue returns the lines of a YAML file with the value at path set.
func setValue(lines, path []string, value string) []string {
	start, end, indent := 0, len(lines), 0
	for depth, key := range path {
		if first := slices.IndexFunc(lines[start:end], isContent); first >= 0 {
			indent = countIndent(lines[start+first])
		}
		at := findKey(lines[start:end], key, indent)
		if at < 0 {
			at = start + contentLen(lines[start:end])
			return slices.Insert(lines, at, newLines(path[depth:], value, indent)...)
		}
		start, end = start+at, blockEnd(lines, start+at, end)
		if depth < len(path)-1 {
			start++
			indent += 2
		}
	}
	return slices.Replace(lines, start, end, newLines(path[len(path)-1:], value, indent)...)
}

// newLines returns one line for each key of path, and the value in the last.
func newLines(path []string, value string, indent int) []string {
	lines := make([]string, len(path))
	for i, key := range path {
		lines[i] = strings.Repeat(" ", indent+2*i) + key + ":"
	}
	lines[len(lines)-1] += " " + value
	return lines
}

// findKey returns the index of the last line with the key, because the parser
// uses the last one, or -1.
func findKey(lines []string, key string, indent int) int {
	for i, line := range slices.Backward(lines) {
		name, _, isPair := strings.Cut(line, ":")
		if isContent(line) && isPair && countIndent(line) == indent && strings.TrimSpace(name) == key {
			return i
		}
	}
	return -1
}

// blockEnd returns the index after the last line that belongs to the key at
// start.
func blockEnd(lines []string, start, end int) int {
	for i := start + 1; i < end; i++ {
		if isContent(lines[i]) && countIndent(lines[i]) <= countIndent(lines[start]) {
			end = i
		}
	}
	return start + contentLen(lines[start:end])
}

// contentLen returns the number of lines up to the last one with content.
func contentLen(lines []string) int {
	for i, line := range slices.Backward(lines) {
		if isContent(line) {
			return i + 1
		}
	}
	return 0
}

// isContent tells if a line is not empty and no comment.
func isContent(line string) bool {
	trimmed := strings.TrimSpace(line)
	return trimmed != "" && !strings.HasPrefix(trimmed, "#")
}

// notSaved marks err as a failure to save an active change.
func notSaved(err error) error {
	if err == nil {
		return nil
	}
	return fmt.Errorf("%w: %w", ErrNotSaved, err)
}
