package acl

import (
	"fmt"
	"strconv"
	"strings"
)

// fileParser reads an ACL file line by line.
type fileParser struct {
	config     *FileConfig
	inRules    bool
	rule       *FileRuleConfig // rule that is open, or nil
	ruleIndent int
	list       *[]string // list of the open rule that takes the next items, or nil
}

// parseACLYAMLToFileConfig parses YAML into FileConfig.
func parseACLYAMLToFileConfig(data []byte) (*FileConfig, error) {
	p := &fileParser{config: &FileConfig{
		Version:       1,
		DefaultPolicy: "deny",
		Rules:         make([]FileRuleConfig, 0),
	}}
	for line := range strings.SplitSeq(string(data), "\n") {
		if err := p.parseLine(line); err != nil {
			return nil, err
		}
	}
	p.closeRule()
	return p.config, nil
}

func (p *fileParser) parseLine(line string) error {
	trimmed := strings.TrimSpace(line)
	if trimmed == "" || strings.HasPrefix(trimmed, "#") {
		return nil
	}
	indent := len(line) - len(strings.TrimLeft(line, " \t"))
	if indent == 0 {
		return p.parseTopLevel(trimmed)
	}
	if p.inRules {
		return p.parseRuleLine(trimmed, indent)
	}
	return nil
}

// parseTopLevel reads a line without indentation.
func (p *fileParser) parseTopLevel(line string) error {
	p.inRules = false
	p.list = nil

	key, value := splitKeyValue(line)
	switch key {
	case "version":
		version, err := strconv.Atoi(value)
		if err != nil {
			return fmt.Errorf("%w: %s", ErrInvalidVersion, value)
		}
		p.config.Version = version
	case "defaultPolicy":
		p.config.DefaultPolicy = unquote(value)
	case "rules":
		p.inRules = value == ""
	}
	return nil
}

// parseRuleLine reads a line below "rules:".
func (p *fileParser) parseRuleLine(line string, indent int) error {
	item, isItem := strings.CutPrefix(line, "- ")
	switch {
	case isItem && indent <= 2:
		return p.openRule(item, indent)
	case p.rule == nil:
		return nil
	case isItem && indent > p.ruleIndent:
		if p.list != nil {
			*p.list = append(*p.list, unquote(strings.TrimSpace(item)))
		}
	case !isItem && strings.Contains(line, ":"):
		return p.parseRuleKey(line)
	}
	return nil
}

// openRule starts a rule. The text after the dash can hold its first key.
func (p *fileParser) openRule(first string, indent int) error {
	p.closeRule()
	p.rule = &FileRuleConfig{}
	p.ruleIndent = indent
	if strings.Contains(first, ":") && !strings.HasPrefix(first, "[") {
		return p.parseRuleKey(first)
	}
	return nil
}

// closeRule stores the open rule.
func (p *fileParser) closeRule() {
	if p.rule != nil {
		p.config.Rules = append(p.config.Rules, *p.rule)
	}
	p.rule = nil
	p.list = nil
}

// parseRuleKey reads a "key: value" pair of the open rule.
func (p *fileParser) parseRuleKey(line string) (err error) {
	p.list = nil

	key, value := splitKeyValue(line)
	value = unquote(value)
	switch key {
	case "target":
		p.rule.Target = value
	case "subject":
		p.rule.Subject = value
	case "scope":
		p.rule.Scope = value
	case "deny":
		p.rule.Deny, err = parseDeny(value)
	case "rights":
		p.openList(&p.rule.Rights, value)
	case "attributes":
		p.openList(&p.rule.Attributes, value)
	}
	return err
}

// parseDeny refuses an unknown value, because a deny rule that is read as false
// allows what its author wanted to forbid.
func parseDeny(value string) (bool, error) {
	switch strings.ToLower(value) {
	case "true", "yes", "on", "1":
		return true, nil
	case "false", "no", "off", "0", "":
		return false, nil
	}
	return false, fmt.Errorf("%w: %s", ErrInvalidDeny, value)
}

// openList fills list from an inline array such as [read, write]. Without an
// inline array the next item lines belong to list.
func (p *fileParser) openList(list *[]string, value string) {
	if !strings.HasPrefix(value, "[") || !strings.HasSuffix(value, "]") {
		p.list = list
		return
	}
	for item := range strings.SplitSeq(value[1:len(value)-1], ",") {
		if item = unquote(strings.TrimSpace(item)); item != "" {
			*list = append(*list, item)
		}
	}
}

func splitKeyValue(line string) (key, value string) {
	key, value, _ = strings.Cut(line, ":")
	return strings.TrimSpace(key), strings.TrimSpace(value)
}

func unquote(s string) string {
	return strings.Trim(s, "\"'")
}
