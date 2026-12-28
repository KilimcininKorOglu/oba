package config

import (
	"fmt"
	"strconv"
	"strings"
	"time"
)

// setting converts one hot-reloadable value from and to text.
type setting struct {
	get func(c *Config) string
	set func(c *Config, value string) error
	// yaml returns the value in the form of the config file.
	yaml func(c *Config) string
	// nodeLocal keeps the value out of a Raft snapshot, because it names a file
	// of one node.
	nodeLocal bool
}

// sectionSettings holds the values that can change at runtime, by lowercase
// section name and key.
var sectionSettings = map[string]map[string]setting{
	"logging": {
		"level":  stringSetting(func(c *Config) *string { return &c.Logging.Level }),
		"format": stringSetting(func(c *Config) *string { return &c.Logging.Format }),
	},
	"server": {
		"maxConnections": intSetting(func(c *Config) *int { return &c.Server.MaxConnections }),
		"readTimeout":    durationSetting(func(c *Config) *time.Duration { return &c.Server.ReadTimeout }),
		"writeTimeout":   durationSetting(func(c *Config) *time.Duration { return &c.Server.WriteTimeout }),
		"tlsCert":        nodeLocal(stringSetting(func(c *Config) *string { return &c.Server.TLSCert })),
		"tlsKey":         nodeLocal(stringSetting(func(c *Config) *string { return &c.Server.TLSKey })),
	},
	"security.ratelimit": {
		"enabled":         boolSetting(func(c *Config) *bool { return &c.Security.RateLimit.Enabled }),
		"maxAttempts":     intSetting(func(c *Config) *int { return &c.Security.RateLimit.MaxAttempts }),
		"lockoutDuration": durationSetting(func(c *Config) *time.Duration { return &c.Security.RateLimit.LockoutDuration }),
	},
	"security.passwordpolicy": {
		"enabled":          boolSetting(func(c *Config) *bool { return &c.Security.PasswordPolicy.Enabled }),
		"minLength":        intSetting(func(c *Config) *int { return &c.Security.PasswordPolicy.MinLength }),
		"requireUppercase": boolSetting(func(c *Config) *bool { return &c.Security.PasswordPolicy.RequireUppercase }),
		"requireLowercase": boolSetting(func(c *Config) *bool { return &c.Security.PasswordPolicy.RequireLowercase }),
		"requireDigit":     boolSetting(func(c *Config) *bool { return &c.Security.PasswordPolicy.RequireDigit }),
		"requireSpecial":   boolSetting(func(c *Config) *bool { return &c.Security.PasswordPolicy.RequireSpecial }),
		"maxAge":           durationSetting(func(c *Config) *time.Duration { return &c.Security.PasswordPolicy.MaxAge }),
		"historyCount":     intSetting(func(c *Config) *int { return &c.Security.PasswordPolicy.HistoryCount }),
	},
	"rest": {
		"rateLimit":   intSetting(func(c *Config) *int { return &c.REST.RateLimit }),
		"tokenTTL":    durationSetting(func(c *Config) *time.Duration { return &c.REST.TokenTTL }),
		"corsOrigins": listSetting(func(c *Config) *[]string { return &c.REST.CORSOrigins }),
	},
}

func nodeLocal(s setting) setting {
	s.nodeLocal = true
	return s
}

func stringSetting(field func(*Config) *string) setting {
	return setting{
		get:  func(c *Config) string { return *field(c) },
		yaml: func(c *Config) string { return yamlString(*field(c)) },
		set: func(c *Config, value string) error {
			*field(c) = value
			return nil
		},
	}
}

func intSetting(field func(*Config) *int) setting {
	get := func(c *Config) string { return strconv.Itoa(*field(c)) }
	return setting{
		get:  get,
		yaml: get,
		set: func(c *Config, value string) error {
			n, err := strconv.Atoi(value)
			if err != nil {
				return ErrInvalidNumber
			}
			*field(c) = n
			return nil
		},
	}
}

func boolSetting(field func(*Config) *bool) setting {
	get := func(c *Config) string { return strconv.FormatBool(*field(c)) }
	return setting{
		get:  get,
		yaml: get,
		set: func(c *Config, value string) error {
			b, err := strconv.ParseBool(value)
			if err != nil {
				return ErrInvalidBool
			}
			*field(c) = b
			return nil
		},
	}
}

func durationSetting(field func(*Config) *time.Duration) setting {
	return setting{
		get:  func(c *Config) string { return field(c).String() },
		yaml: func(c *Config) string { return formatDuration(*field(c)) },
		set: func(c *Config, value string) error {
			if value == "" {
				return ErrInvalidDuration
			}
			d, err := parseDuration(value)
			if err != nil {
				return err
			}
			*field(c) = d
			return nil
		},
	}
}

// listSetting stores a list as text with a comma between the items.
func listSetting(field func(*Config) *[]string) setting {
	return setting{
		get:  func(c *Config) string { return strings.Join(*field(c), ",") },
		yaml: func(c *Config) string { return yamlArray(*field(c)) },
		set: func(c *Config, value string) error {
			*field(c) = []string{}
			if value != "" {
				*field(c) = strings.Split(value, ",")
			}
			return nil
		},
	}
}

// withSettings returns a copy of c with the values of data set in section. It
// changes nothing in c. Keys that cannot change at runtime are ignored.
func (c *Config) withSettings(section string, data map[string]string) (*Config, error) {
	settings, ok := sectionSettings[strings.ToLower(section)]
	if !ok {
		return nil, fmt.Errorf("unknown or read-only section: %s", section)
	}

	changed := copyConfig(c)
	for key, value := range data {
		s, ok := settings[key]
		if !ok {
			continue
		}
		if err := s.set(changed, value); err != nil {
			return nil, fmt.Errorf("%s.%s: %w", section, key, err)
		}
	}
	return changed, nil
}

// withChanges returns a copy of c with the settings that differ between older
// and newer set to the values of newer.
func (c *Config) withChanges(older, newer *Config) (*Config, error) {
	changed := copyConfig(c)
	for section, settings := range sectionSettings {
		for key, s := range settings {
			if s.get(older) == s.get(newer) {
				continue
			}
			if err := s.set(changed, s.get(newer)); err != nil {
				return nil, fmt.Errorf("%s.%s: %w", section, key, err)
			}
		}
	}
	return changed, nil
}

// snapshotSettings returns the replicated values, keyed by section and key.
func (c *Config) snapshotSettings() map[string]string {
	data := make(map[string]string)
	for section, settings := range sectionSettings {
		for key, s := range settings {
			if !s.nodeLocal {
				data[section+"."+key] = s.get(c)
			}
		}
	}
	return data
}

// withSnapshot returns a copy of c with the values of snapshotSettings set.
func (c *Config) withSnapshot(data map[string]string) (*Config, error) {
	changed := copyConfig(c)
	for section, settings := range sectionSettings {
		for key, s := range settings {
			value, ok := data[section+"."+key]
			if !ok || s.nodeLocal {
				continue
			}
			if err := s.set(changed, value); err != nil {
				return nil, fmt.Errorf("%s.%s: %w", section, key, err)
			}
		}
	}
	return changed, nil
}

// ToStringMap converts the values of a JSON object to text for Raft. It refuses
// null and nested objects, because no setting holds them.
func ToStringMap(data map[string]any) (map[string]string, error) {
	result := make(map[string]string, len(data))
	for key, value := range data {
		text, err := settingText(value)
		if err != nil {
			return nil, fmt.Errorf("%s: %w", key, err)
		}
		result[key] = text
	}
	return result, nil
}

func settingText(value any) (string, error) {
	switch v := value.(type) {
	case string:
		return v, nil
	case float64:
		return strconv.FormatFloat(v, 'f', -1, 64), nil
	case bool:
		return strconv.FormatBool(v), nil
	case []any:
		return listText(v)
	default:
		return "", ErrInvalidValueType
	}
}

func listText(items []any) (string, error) {
	texts := make([]string, len(items))
	for i, item := range items {
		text, ok := item.(string)
		if !ok {
			return "", ErrInvalidValueType
		}
		texts[i] = text
	}
	return strings.Join(texts, ","), nil
}
