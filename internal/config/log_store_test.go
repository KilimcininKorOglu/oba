package config

import (
	"testing"
	"time"
)

// A negative age would lie in the future, so every entry and every archive would
// be too old. docs/configuration.md: 0 means no limit.
func TestNegativeLogRetentionIsRefused(t *testing.T) {
	for age, valid := range map[time.Duration]bool{-time.Second: false, 0: true, time.Hour: true} {
		config := DefaultConfig()
		config.Logging.Store.MaxAge = age
		checkOnlyError(t, config, "logging.store.maxAge", valid)
	}
	for days, valid := range map[int]bool{-1: false, 0: true, 30: true} {
		config := DefaultConfig()
		config.Logging.Store.RetainDays = days
		checkOnlyError(t, config, "logging.store.retainDays", valid)
	}
}
