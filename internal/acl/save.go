package acl

import (
	"errors"
	"fmt"
	"os"
	"strings"

	"github.com/KilimcininKorOglu/oba/internal/fsutil"
)

var errRulesNotStorable = errors.New("the ACL file cannot hold a value of the rules")

// SaveToFile writes the current rules to the ACL file.
func (m *Manager) SaveToFile() error {
	if !m.IsFileMode() {
		return errNoFile
	}
	m.changeMu.Lock()
	defer m.changeMu.Unlock()
	return m.save()
}

// save writes the current rules to the ACL file. The comments before the first
// setting stay. The caller holds changeMu.
func (m *Manager) save() error {
	text, err := os.ReadFile(m.filePath) // #nosec G304 -- path is the aclFile setting
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		return fmt.Errorf("failed to read ACL file: %w", err)
	}
	rules := configToYAML(m.GetConfig())

	// A quote, a line break or a ${VAR} in a value would give other rules.
	parsed, err := ParseACLYAML([]byte(rules))
	if err != nil || configToYAML(parsed) != rules {
		return errors.Join(errRulesNotStorable, err)
	}
	if err := fsutil.WriteFile(m.filePath, []byte(headComment(string(text))+rules)); err != nil {
		return fmt.Errorf("failed to write ACL file: %w", err)
	}
	m.logInfo("ACL saved to file", "file", m.filePath)
	if err := m.useFile(parsed, false); !errors.Is(err, ErrReplicatedRules) {
		return err
	}
	return nil
}

// headComment returns the comments and empty lines at the start of a file.
func headComment(text string) string {
	length := 0
	for line := range strings.Lines(text) {
		if trimmed := strings.TrimSpace(line); trimmed != "" && !strings.HasPrefix(trimmed, "#") {
			break
		}
		length += len(line)
	}
	return text[:length]
}

// configToYAML returns the rules in the form of the ACL file.
func configToYAML(config *Config) string {
	var sb strings.Builder
	fmt.Fprintf(&sb, "version: 1\ndefaultPolicy: %s\nrules:\n", config.DefaultPolicy)
	for _, rule := range config.Rules {
		fmt.Fprintf(&sb, "  - target: %s\n", quote(rule.Target))
		fmt.Fprintf(&sb, "    subject: %s\n", quote(rule.Subject))
		fmt.Fprintf(&sb, "    scope: %s\n", rule.Scope)
		sb.WriteString("    rights:\n")
		for _, right := range rightsToStrings(rule.Rights) {
			fmt.Fprintf(&sb, "      - %s\n", right)
		}
		if len(rule.Attributes) > 0 {
			sb.WriteString("    attributes:\n")
			for _, attribute := range rule.Attributes {
				fmt.Fprintf(&sb, "      - %s\n", quote(attribute))
			}
		}
		if rule.Deny {
			sb.WriteString("    deny: true\n")
		}
	}
	return sb.String()
}

// quote writes a string without escapes, because the parser reads the text
// between the outer quotes as it is. A DN can hold a backslash, and YAML has no
// backslash escapes between single quotes.
func quote(s string) string {
	if strings.ContainsAny(s, `"\`) {
		return "'" + s + "'"
	}
	return `"` + s + `"`
}
