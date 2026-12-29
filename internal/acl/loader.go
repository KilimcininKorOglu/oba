package acl

import (
	"errors"
	"fmt"
	"os"
	"regexp"
	"strings"

	"github.com/KilimcininKorOglu/oba/internal/yamltext"
)

// Loader errors.
var (
	ErrFileNotFound   = errors.New("acl: file not found")
	ErrInvalidYAML    = errors.New("acl: invalid YAML format")
	ErrInvalidVersion = errors.New("acl: invalid version")
	ErrInvalidPolicy  = errors.New("acl: invalid default policy")
	ErrInvalidRight   = errors.New("acl: invalid right")
	ErrInvalidScope   = errors.New("acl: invalid scope")
	ErrInvalidDeny    = errors.New("acl: deny must be true or false")
	ErrMissingTarget  = errors.New("acl: missing target")
	ErrMissingSubject = errors.New("acl: missing subject")
	ErrMissingRights  = errors.New("acl: missing rights")
	ErrInvalidName    = errors.New("acl: invalid DN")
)

// FileConfig represents the ACL file structure.
type FileConfig struct {
	Version       int              `yaml:"version"`
	DefaultPolicy string           `yaml:"defaultPolicy"`
	Rules         []FileRuleConfig `yaml:"rules"`
}

// FileRuleConfig represents a single rule in the ACL file.
type FileRuleConfig struct {
	Target     string   `yaml:"target"`
	Subject    string   `yaml:"subject"`
	Scope      string   `yaml:"scope"`
	Rights     []string `yaml:"rights"`
	Attributes []string `yaml:"attributes"`
	Deny       bool     `yaml:"deny"`
}

// LoadFromFile loads ACL configuration from a YAML file.
func LoadFromFile(path string) (*Config, error) {
	data, err := os.ReadFile(path) // #nosec G304 -- path is the aclFile setting
	if err != nil {
		if os.IsNotExist(err) {
			return nil, ErrFileNotFound
		}
		return nil, fmt.Errorf("acl: failed to read file: %w", err)
	}
	return ParseACLYAML(data)
}

// ParseACLYAML parses ACL configuration from YAML bytes.
func ParseACLYAML(data []byte) (*Config, error) {
	data = substituteEnvVars(yamltext.StripComments(data))

	fileConfig, err := parseACLYAMLToFileConfig(data)
	if err != nil {
		return nil, err
	}

	return convertFileConfig(fileConfig)
}

// substituteEnvVars replaces ${VAR} and ${VAR:-default} patterns.
func substituteEnvVars(data []byte) []byte {
	re := regexp.MustCompile(`\$\{([^}]+)\}`)

	return re.ReplaceAllFunc(data, func(match []byte) []byte {
		content := string(match[2 : len(match)-1])

		if before, after, ok := strings.Cut(content, ":-"); ok {
			varName := before
			defaultVal := after
			if val := os.Getenv(varName); val != "" {
				return []byte(val)
			}
			return []byte(defaultVal)
		}

		return []byte(os.Getenv(content))
	})
}

// convertFileConfig converts FileConfig to acl.Config.
func convertFileConfig(fc *FileConfig) (*Config, error) {
	// Validate version
	if fc.Version < 1 {
		return nil, fmt.Errorf("%w: must be >= 1", ErrInvalidVersion)
	}

	// Validate default policy
	policy := strings.ToLower(fc.DefaultPolicy)
	if policy != "allow" && policy != "deny" && policy != "" {
		return nil, fmt.Errorf("%w: %s (must be allow or deny)", ErrInvalidPolicy, fc.DefaultPolicy)
	}

	config := NewConfig()
	if policy != "" {
		config.SetDefaultPolicy(policy)
	}

	for i, rule := range fc.Rules {
		aclRule, err := convertRule(&rule, i)
		if err != nil {
			return nil, err
		}
		config.AddRule(aclRule)
	}

	return config, nil
}

// convertRule converts FileRuleConfig to ACL.
func convertRule(r *FileRuleConfig, index int) (*ACL, error) {
	// Validate required fields
	if r.Target == "" {
		return nil, fmt.Errorf("rule %d: %w", index, ErrMissingTarget)
	}
	if r.Subject == "" {
		return nil, fmt.Errorf("rule %d: %w", index, ErrMissingSubject)
	}
	if len(r.Rights) == 0 {
		return nil, fmt.Errorf("rule %d: %w", index, ErrMissingRights)
	}

	rights, err := ParseRights(r.Rights)
	if err != nil {
		return nil, fmt.Errorf("rule %d: %w", index, err)
	}

	acl := NewACL(r.Target, r.Subject, rights)

	// Scope
	if r.Scope != "" {
		scope, err := ParseScope(r.Scope)
		if err != nil {
			return nil, fmt.Errorf("rule %d: %w", index, err)
		}
		acl.WithScope(scope)
	}

	// Attributes
	if len(r.Attributes) > 0 {
		acl.WithAttributes(r.Attributes...)
	}

	// Deny
	acl.WithDeny(r.Deny)

	if err := acl.checkNames(); err != nil {
		return nil, fmt.Errorf("rule %d: %w", index, err)
	}
	return acl, nil
}

// ParseRights converts string rights to Right flags.
func ParseRights(rights []string) (Right, error) {
	var result Right

	for _, r := range rights {
		switch strings.ToLower(strings.TrimSpace(r)) {
		case "read":
			result |= Read
		case "write":
			result |= Write
		case "add":
			result |= Add
		case "delete":
			result |= Delete
		case "search":
			result |= Search
		case "compare":
			result |= Compare
		case "proxy":
			result |= Proxy
		case "all":
			result |= All
		default:
			return 0, fmt.Errorf("%w: %s", ErrInvalidRight, r)
		}
	}

	return result, nil
}

// ParseScope converts string scope to Scope.
func ParseScope(s string) (Scope, error) {
	switch strings.ToLower(strings.TrimSpace(s)) {
	case "base":
		return ScopeBase, nil
	case "one", "onelevel":
		return ScopeOne, nil
	case "sub", "subtree", "":
		return ScopeSubtree, nil
	default:
		return 0, fmt.Errorf("%w: %s", ErrInvalidScope, s)
	}
}
