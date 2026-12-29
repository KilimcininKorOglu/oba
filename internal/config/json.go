package config

import (
	"fmt"
	"strings"
)

// ConfigJSON represents config in JSON format with sensitive data masked.
type ConfigJSON struct {
	Server    ServerConfigJSON    `json:"server"`
	Directory DirectoryConfigJSON `json:"directory"`
	Logging   LogConfigJSON       `json:"logging"`
	Security  SecurityConfigJSON  `json:"security"`
	REST      RESTConfigJSON      `json:"rest"`
	Storage   StorageConfigJSON   `json:"storage"`
}

// DirectoryConfigJSON represents directory config in JSON.
type DirectoryConfigJSON struct {
	BaseDN string `json:"baseDN"`
	RootDN string `json:"rootDN"`
}

// ServerConfigJSON represents server config in JSON.
type ServerConfigJSON struct {
	Address        string `json:"address"`
	TLSAddress     string `json:"tlsAddress,omitempty"`
	MaxConnections int    `json:"maxConnections"`
	ReadTimeout    string `json:"readTimeout"`
	WriteTimeout   string `json:"writeTimeout"`
	TLSCert        string `json:"tlsCert,omitempty"`
	TLSKey         string `json:"tlsKey,omitempty"`
	TLSClientCA    string `json:"tlsClientCA,omitempty"`
}

// LogConfigJSON represents logging config in JSON.
type LogConfigJSON struct {
	Level  string `json:"level"`
	Format string `json:"format"`
	Output string `json:"output"`
}

// SecurityConfigJSON represents security config in JSON.
type SecurityConfigJSON struct {
	AllowPlaintextBind bool                     `json:"allowPlaintextBind"`
	RateLimit          RateLimitConfigJSON      `json:"rateLimit"`
	PasswordPolicy     PasswordPolicyConfigJSON `json:"passwordPolicy"`
	Encryption         EncryptionConfigJSON     `json:"encryption"`
}

// RateLimitConfigJSON represents rate limit config in JSON.
type RateLimitConfigJSON struct {
	Enabled         bool   `json:"enabled"`
	MaxAttempts     int    `json:"maxAttempts"`
	LockoutDuration string `json:"lockoutDuration"`
}

// PasswordPolicyConfigJSON represents password policy config in JSON.
type PasswordPolicyConfigJSON struct {
	Enabled          bool   `json:"enabled"`
	MinLength        int    `json:"minLength"`
	RequireUppercase bool   `json:"requireUppercase"`
	RequireLowercase bool   `json:"requireLowercase"`
	RequireDigit     bool   `json:"requireDigit"`
	RequireSpecial   bool   `json:"requireSpecial"`
	MaxAge           string `json:"maxAge"`
	HistoryCount     int    `json:"historyCount"`
}

// EncryptionConfigJSON represents encryption config in JSON.
type EncryptionConfigJSON struct {
	Enabled bool   `json:"enabled"`
	KeyFile string `json:"keyFile,omitempty"`
}

// RESTConfigJSON represents REST config in JSON.
type RESTConfigJSON struct {
	Enabled     bool     `json:"enabled"`
	Address     string   `json:"address"`
	RateLimit   int      `json:"rateLimit"`
	TokenTTL    string   `json:"tokenTTL"`
	CORSOrigins []string `json:"corsOrigins"`
	JWTSecret   string   `json:"jwtSecret"`
}

// StorageConfigJSON represents storage config in JSON.
type StorageConfigJSON struct {
	DataDir            string `json:"dataDir"`
	PageSize           int    `json:"pageSize"`
	BufferPoolSize     string `json:"bufferPoolSize"`
	CheckpointInterval string `json:"checkpointInterval"`
}

// ToJSON returns config as JSON-serializable struct with sensitive data masked.
func (m *ConfigManager) ToJSON() *ConfigJSON {
	c := m.GetConfig()
	return &ConfigJSON{
		Server:    serverJSON(&c.Server),
		Directory: DirectoryConfigJSON{BaseDN: c.Directory.BaseDN, RootDN: c.Directory.RootDN},
		Logging:   loggingJSON(&c.Logging),
		Security:  securityJSON(&c.Security),
		REST:      restJSON(&c.REST),
		Storage:   storageJSON(&c.Storage),
	}
}

// GetSection returns a specific config section.
func (m *ConfigManager) GetSection(section string) (any, error) {
	c := m.GetConfig()

	switch strings.ToLower(section) {
	case "server":
		return serverJSON(&c.Server), nil
	case "logging":
		return loggingJSON(&c.Logging), nil
	case "security":
		return securityJSON(&c.Security), nil
	case "rest":
		return restJSON(&c.REST), nil
	case "storage":
		return storageJSON(&c.Storage), nil
	default:
		return nil, fmt.Errorf("unknown section: %s", section)
	}
}

func serverJSON(c *ServerConfig) ServerConfigJSON {
	return ServerConfigJSON{
		Address:        c.Address,
		TLSAddress:     c.TLSAddress,
		MaxConnections: c.MaxConnections,
		ReadTimeout:    c.ReadTimeout.String(),
		WriteTimeout:   c.WriteTimeout.String(),
		TLSCert:        c.TLSCert,
		TLSKey:         c.TLSKey,
		TLSClientCA:    c.TLSClientCA,
	}
}

func loggingJSON(c *LogConfig) LogConfigJSON {
	return LogConfigJSON{Level: c.Level, Format: c.Format, Output: c.Output}
}

func securityJSON(c *SecurityConfig) SecurityConfigJSON {
	return SecurityConfigJSON{
		AllowPlaintextBind: c.AllowPlaintextBind,
		RateLimit: RateLimitConfigJSON{
			Enabled:         c.RateLimit.Enabled,
			MaxAttempts:     c.RateLimit.MaxAttempts,
			LockoutDuration: c.RateLimit.LockoutDuration.String(),
		},
		PasswordPolicy: PasswordPolicyConfigJSON{
			Enabled:          c.PasswordPolicy.Enabled,
			MinLength:        c.PasswordPolicy.MinLength,
			RequireUppercase: c.PasswordPolicy.RequireUppercase,
			RequireLowercase: c.PasswordPolicy.RequireLowercase,
			RequireDigit:     c.PasswordPolicy.RequireDigit,
			RequireSpecial:   c.PasswordPolicy.RequireSpecial,
			MaxAge:           c.PasswordPolicy.MaxAge.String(),
			HistoryCount:     c.PasswordPolicy.HistoryCount,
		},
		Encryption: EncryptionConfigJSON{Enabled: c.Encryption.Enabled, KeyFile: c.Encryption.KeyFile},
	}
}

func restJSON(c *RESTConfig) RESTConfigJSON {
	return RESTConfigJSON{
		Enabled:     c.Enabled,
		Address:     c.Address,
		RateLimit:   c.RateLimit,
		TokenTTL:    c.TokenTTL.String(),
		CORSOrigins: c.CORSOrigins,
		JWTSecret:   "********",
	}
}

func storageJSON(c *StorageConfig) StorageConfigJSON {
	return StorageConfigJSON{
		DataDir:            c.DataDir,
		PageSize:           c.PageSize,
		BufferPoolSize:     c.BufferPoolSize,
		CheckpointInterval: c.CheckpointInterval.String(),
	}
}
