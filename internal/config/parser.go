// Package config provides configuration parsing and management for the Oba LDAP server.
package config

import (
	"errors"
	"fmt"
	"os"
	"regexp"
	"strconv"
	"strings"
	"time"

	"github.com/KilimcininKorOglu/oba/internal/yamltext"
)

// Parser errors.
var (
	ErrInvalidYAML       = errors.New("invalid YAML format")
	ErrInvalidIndent     = errors.New("invalid indentation")
	ErrUnexpectedToken   = errors.New("unexpected token")
	ErrInvalidDuration   = errors.New("invalid duration format")
	ErrInvalidNumber     = errors.New("invalid number format")
	ErrInvalidBool       = errors.New("invalid boolean format")
	ErrInvalidValueType  = errors.New("value must be a string, a number, a boolean or a list of strings")
	ErrFileNotFound      = errors.New("configuration file not found")
	ErrInvalidListItem   = errors.New("invalid list item format")
	ErrMissingConfigFile = errors.New("config file path is required")
	ErrMissingOnChange   = errors.New("onChange callback is required")
)

// envPattern matches ${VAR} and ${VAR:-default}.
var envPattern = regexp.MustCompile(`\$\{([^}]+)\}`)

// LoadConfig loads configuration from a file path.
// It reads the file, substitutes environment variables, parses YAML,
// and applies defaults for missing values.
func LoadConfig(path string) (*Config, error) {
	data, err := os.ReadFile(path) // #nosec G304 -- path is the --config flag of the operator
	if err != nil {
		if os.IsNotExist(err) {
			return nil, ErrFileNotFound
		}
		return nil, err
	}

	return ParseConfig(data)
}

// ParseConfig parses configuration from YAML data.
// It substitutes environment variables and applies defaults for missing values.
func ParseConfig(data []byte) (*Config, error) {
	config := DefaultConfig()
	if err := parseYAML(substituteEnvVars(yamltext.StripComments(data)), config); err != nil {
		return nil, err
	}
	return config, nil
}

// substituteEnvVars replaces ${VAR} and ${VAR:-default} patterns with environment variable values.
func substituteEnvVars(data []byte) []byte {
	return envPattern.ReplaceAllFunc(data, func(match []byte) []byte {
		name, defaultValue, _ := strings.Cut(string(match[2:len(match)-1]), ":-")
		if value := os.Getenv(name); value != "" {
			return []byte(value)
		}
		return []byte(defaultValue)
	})
}

// yamlNode represents a parsed YAML node.
type yamlNode struct {
	key          string
	value        string
	indent       int
	children     []*yamlNode
	isList       bool
	isListObject bool // true when list item contains key: value (- key: value)
	listItems    []string
}

// parseYAML parses YAML data into the config struct.
func parseYAML(data []byte, config *Config) error {
	root := &yamlNode{indent: -1}
	if err := buildTree(strings.Split(string(data), "\n"), root); err != nil {
		return err
	}
	return applyConfig(root, config)
}

// buildTree builds a tree structure from YAML lines.
func buildTree(lines []string, root *yamlNode) error {
	stack := []*yamlNode{root}

	for _, line := range lines {
		// Skip empty lines and comments
		trimmed := strings.TrimSpace(line)
		if trimmed == "" || strings.HasPrefix(trimmed, "#") {
			continue
		}

		indent := countIndent(line)
		node, err := parseLine(trimmed, indent)
		if err != nil {
			return err
		}

		// Find parent based on indentation
		for len(stack) > 1 && stack[len(stack)-1].indent >= indent {
			stack = stack[:len(stack)-1]
		}
		if opened := stack[len(stack)-1].add(node); opened != nil {
			stack = append(stack, opened)
		}
	}

	return nil
}

// add stores a parsed line below n. It returns the node that the next deeper
// lines belong to, or nil for a simple list item.
func (n *yamlNode) add(node *yamlNode) *yamlNode {
	if node.isListObject {
		// "- key: value" starts a new object with key as its first field.
		first := &yamlNode{key: node.key, value: node.value, indent: node.indent + 2}
		node = &yamlNode{indent: node.indent, children: []*yamlNode{first}}
	} else if node.isList {
		n.listItems = append(n.listItems, node.value)
		return nil
	}
	n.children = append(n.children, node)
	return node
}

// countIndent counts the number of leading spaces.
func countIndent(line string) int {
	count := 0
	for _, ch := range line {
		switch ch {
		case ' ':
			count++
		case '\t':
			count += 2 // Treat tab as 2 spaces
		default:
			return count
		}
	}
	return count
}

// parseLine parses a single YAML line.
func parseLine(line string, indent int) (*yamlNode, error) {
	content, isList := strings.CutPrefix(line, "- ")
	key, value, isPair := strings.Cut(content, ":")
	if isPair && (!isList || !isScalarItem(content)) {
		return &yamlNode{
			key:          strings.TrimSpace(key),
			value:        unquote(strings.TrimSpace(value)),
			indent:       indent,
			isList:       isList,
			isListObject: isList,
		}, nil
	}
	if !isList {
		return nil, ErrInvalidYAML
	}
	return &yamlNode{
		value:  unquote(strings.TrimSpace(content)),
		indent: indent,
		isList: true,
	}, nil
}

// isScalarItem tells if a list item is a plain value and not "key: value". A
// colon only ends a key when a space or the end of the line follows it, so a URL
// is a value.
func isScalarItem(item string) bool {
	if unquote(item) != item {
		return true
	}
	return !strings.Contains(item, ": ") && !strings.HasSuffix(item, ":")
}

// unquote removes surrounding quotes from a string.
func unquote(s string) string {
	if len(s) >= 2 {
		if (s[0] == '"' && s[len(s)-1] == '"') || (s[0] == '\'' && s[len(s)-1] == '\'') {
			return s[1 : len(s)-1]
		}
	}
	return s
}

// parseInlineArray parses inline array format like ["a", "b", "c"]
func parseInlineArray(s string) []string {
	s = strings.TrimSpace(s)
	if !strings.HasPrefix(s, "[") || !strings.HasSuffix(s, "]") {
		return nil
	}

	// Remove brackets
	s = s[1 : len(s)-1]
	if s == "" {
		return []string{}
	}

	var result []string
	for item := range strings.SplitSeq(s, ",") {
		item = unquote(strings.TrimSpace(item))
		if item != "" {
			result = append(result, item)
		}
	}
	return result
}

// parseDuration parses a duration string supporting formats like "30s", "5m", "1h", "90d".
func parseDuration(s string) (time.Duration, error) {
	s = strings.TrimSpace(s)
	if s == "" {
		return 0, nil
	}

	// Check for day suffix (not supported by time.ParseDuration)
	if numStr, ok := strings.CutSuffix(s, "d"); ok {
		days, err := strconv.Atoi(numStr)
		if err != nil {
			return 0, ErrInvalidDuration
		}
		return time.Duration(days) * 24 * time.Hour, nil
	}

	// Use standard library for other formats
	dur, err := time.ParseDuration(s)
	if err != nil {
		return 0, ErrInvalidDuration
	}
	return dur, nil
}

// parseBool refuses an unknown value, because a switch that is read as false can
// turn off the encryption or allow what a deny rule wanted to forbid.
func parseBool(s string) (bool, error) {
	switch strings.ToLower(strings.TrimSpace(s)) {
	case "true", "yes", "on", "1":
		return true, nil
	case "false", "no", "off", "0":
		return false, nil
	}
	return false, fmt.Errorf("%w: %s", ErrInvalidBool, s)
}
