package config

import (
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/KilimcininKorOglu/oba/internal/testutil"
)

// RFC 7518, 3.2: a key for HS256 has at least 256 bits. Without one the server
// creates its own.
func TestShortTokenKeyIsRefused(t *testing.T) {
	for key, valid := range map[string]bool{
		"":                      true,
		"x":                     false,
		strings.Repeat("x", 31): false,
		strings.Repeat("x", 32): true,
		strings.Repeat("ş", 16): true, // 32 bytes.
		strings.Repeat("x", 64): true,
	} {
		config := DefaultConfig()
		config.REST.JWTSecret = key
		checkOnlyError(t, config, "rest.jwtSecret", valid)
	}
}

// A token counts whole seconds, so a shorter life would end at once.
func TestShortTokenLifeIsRefused(t *testing.T) {
	for life, valid := range map[time.Duration]bool{0: false, 999 * time.Millisecond: false, time.Second: true} {
		config := DefaultConfig()
		config.REST.TokenTTL = life
		checkOnlyError(t, config, "rest.tokenTTL", valid)
	}
}

func checkOnlyError(t *testing.T, config *Config, field string, valid bool) {
	t.Helper()
	errs := ValidateConfig(config)
	if valid {
		testutil.Equal(t, "errors", len(errs), 0)
		return
	}
	var invalid ValidationError
	if len(errs) != 1 || !errors.As(errs[0], &invalid) || invalid.Field != field {
		t.Errorf("errors = %v, want one for %s", errs, field)
	}
}
