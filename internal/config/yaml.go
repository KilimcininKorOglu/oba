package config

import (
	"fmt"
	"reflect"
	"strings"
	"time"
)

// YAML returns the config as a file that ParseConfig reads back to the same
// config. It writes every field with a yaml tag, so a new setting cannot be
// forgotten here. An empty string is left out, because it selects the default.
func (c *Config) YAML() string {
	var sections []string
	for field, value := range reflect.ValueOf(*c).Fields() {
		if lines := yamlField(field.Tag.Get("yaml"), value); lines != nil {
			sections = append(sections, strings.Join(lines, "\n")+"\n")
		}
	}
	return strings.Join(sections, "\n")
}

// yamlFields returns the lines of all fields of a struct.
func yamlFields(v reflect.Value) []string {
	var lines []string
	for field, value := range v.Fields() {
		lines = append(lines, yamlField(field.Tag.Get("yaml"), value)...)
	}
	return lines
}

// yamlField returns the lines of one setting.
func yamlField(key string, v reflect.Value) []string {
	switch value := v.Interface().(type) {
	case string:
		if value == "" {
			return nil
		}
		return []string{key + ": " + yamlString(value)}
	case []string:
		return []string{key + ": " + yamlArray(value)}
	case time.Duration:
		return []string{key + ": " + formatDuration(value)}
	}

	switch v.Kind() {
	case reflect.Struct:
		return append([]string{key + ":"}, indented("  ", "  ", yamlFields(v))...)
	case reflect.Slice:
		return yamlList(key, v)
	default:
		return []string{fmt.Sprintf("%s: %v", key, v)}
	}
}

// yamlList returns the lines of a list of structs.
func yamlList(key string, v reflect.Value) []string {
	if v.Len() == 0 {
		return nil
	}
	lines := []string{key + ":"}
	for i := range v.Len() {
		lines = append(lines, indented("  - ", "    ", yamlFields(v.Index(i)))...)
	}
	return lines
}

// indented puts first before the first line and rest before the others.
func indented(first, rest string, lines []string) []string {
	result := make([]string, len(lines))
	for i, line := range lines {
		prefix := rest
		if i == 0 {
			prefix = first
		}
		result[i] = prefix + line
	}
	return result
}

func yamlArray(values []string) string {
	quoted := make([]string, len(values))
	for i, value := range values {
		quoted[i] = yamlString(value)
	}
	return "[" + strings.Join(quoted, ", ") + "]"
}

// yamlString quotes a string without escapes, because the parser reads the text
// between the outer quotes as it is. YAML has no backslash escapes between
// single quotes.
func yamlString(s string) string {
	if strings.ContainsAny(s, `"\`) {
		return "'" + s + "'"
	}
	return `"` + s + `"`
}

// formatDuration writes whole days as days, such as 90d.
func formatDuration(d time.Duration) string {
	const day = 24 * time.Hour
	if d > 0 && d%day == 0 {
		return fmt.Sprintf("%dd", d/day)
	}
	return d.String()
}
