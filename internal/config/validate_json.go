package config

import (
	"fmt"
	"time"
)

// ValidateJSON returns what is wrong with a config in the form of ToJSON. The
// secrets, which that form masks, keep their present values.
func (m *ConfigManager) ValidateJSON(c *ConfigJSON) []error {
	config := copyConfig(m.GetConfig())
	config.Directory.BaseDN, config.Directory.RootDN = c.Directory.BaseDN, c.Directory.RootDN
	c.Server.copyTo(&config.Server)
	config.Logging.Level, config.Logging.Format, config.Logging.Output = c.Logging.Level, c.Logging.Format, c.Logging.Output
	c.Security.copyTo(&config.Security)
	config.REST.Enabled, config.REST.Address = c.REST.Enabled, c.REST.Address
	config.REST.RateLimit, config.REST.CORSOrigins = c.REST.RateLimit, c.REST.CORSOrigins
	config.Storage.DataDir, config.Storage.PageSize = c.Storage.DataDir, c.Storage.PageSize
	config.Storage.BufferPoolSize = c.Storage.BufferPoolSize

	return append(parseDurations([]durationField{
		{"server.readTimeout", c.Server.ReadTimeout, &config.Server.ReadTimeout},
		{"server.writeTimeout", c.Server.WriteTimeout, &config.Server.WriteTimeout},
		{"security.rateLimit.lockoutDuration", c.Security.RateLimit.LockoutDuration, &config.Security.RateLimit.LockoutDuration},
		{"security.passwordPolicy.maxAge", c.Security.PasswordPolicy.MaxAge, &config.Security.PasswordPolicy.MaxAge},
		{"rest.tokenTTL", c.REST.TokenTTL, &config.REST.TokenTTL},
		{"storage.checkpointInterval", c.Storage.CheckpointInterval, &config.Storage.CheckpointInterval},
	}), ValidateConfig(config)...)
}

type durationField struct {
	name   string
	text   string
	target *time.Duration
}

// parseDurations sets the targets. A target whose text is invalid keeps its value.
func parseDurations(fields []durationField) []error {
	var errs []error
	for _, field := range fields {
		d, err := parseDuration(field.text)
		if err != nil {
			errs = append(errs, ValidationError{Field: field.name, Message: fmt.Sprintf("%v: %q", err, field.text)})
			continue
		}
		*field.target = d
	}
	return errs
}

func (c *ServerConfigJSON) copyTo(config *ServerConfig) {
	config.Address, config.TLSAddress = c.Address, c.TLSAddress
	config.TLSCert, config.TLSKey, config.TLSClientCA = c.TLSCert, c.TLSKey, c.TLSClientCA
	config.MaxConnections = c.MaxConnections
}

func (c *SecurityConfigJSON) copyTo(config *SecurityConfig) {
	config.AllowPlaintextBind = c.AllowPlaintextBind
	config.RateLimit.Enabled, config.RateLimit.MaxAttempts = c.RateLimit.Enabled, c.RateLimit.MaxAttempts
	config.Encryption.Enabled, config.Encryption.KeyFile = c.Encryption.Enabled, c.Encryption.KeyFile

	policy := &config.PasswordPolicy
	policy.Enabled, policy.MinLength = c.PasswordPolicy.Enabled, c.PasswordPolicy.MinLength
	policy.RequireUppercase, policy.RequireLowercase = c.PasswordPolicy.RequireUppercase, c.PasswordPolicy.RequireLowercase
	policy.RequireDigit, policy.RequireSpecial = c.PasswordPolicy.RequireDigit, c.PasswordPolicy.RequireSpecial
	policy.HistoryCount = c.PasswordPolicy.HistoryCount
}
