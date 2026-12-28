// Package password provides password policy configuration and validation
// for the Oba LDAP server.
package password

import (
	"strings"
	"time"
	"unicode"
)

// Policy defines password complexity rules, expiration settings, and lockout parameters.
type Policy struct {
	// Enabled indicates whether password policy enforcement is active
	Enabled bool

	// MinLength is the minimum required password length
	MinLength int

	// MaxLength is the maximum allowed password length (0 = unlimited)
	MaxLength int

	// RequireUppercase requires at least one uppercase letter
	RequireUppercase bool

	// RequireLowercase requires at least one lowercase letter
	RequireLowercase bool

	// RequireDigit requires at least one numeric digit
	RequireDigit bool

	// RequireSpecial requires at least one special character
	RequireSpecial bool

	// MaxAge is the maximum password age before expiration (0 = never expires)
	MaxAge time.Duration

	// MinAge is the minimum time before a password can be changed
	MinAge time.Duration

	// HistoryCount is the number of old passwords to remember (0 = no history)
	HistoryCount int

	// MaxFailures is the number of failed attempts before lockout (0 = no lockout)
	MaxFailures int

	// LockoutDuration is how long an account stays locked after MaxFailures
	LockoutDuration time.Duration

	// AllowUserChange indicates whether users can change their own password
	AllowUserChange bool

	// MustChangeOnReset requires password change after admin reset
	MustChangeOnReset bool
}

// ValidationError represents a password validation failure.
type ValidationError struct {
	Code    ValidationErrorCode
	Message string
}

// Error implements the error interface.
func (e *ValidationError) Error() string {
	return e.Message
}

// ValidationErrorCode represents specific validation failure types.
type ValidationErrorCode int

const (
	// ErrTooShort indicates password is shorter than MinLength
	ErrTooShort ValidationErrorCode = iota + 1

	// ErrTooLong indicates password exceeds MaxLength
	ErrTooLong

	// ErrNoUppercase indicates missing required uppercase letter
	ErrNoUppercase

	// ErrNoLowercase indicates missing required lowercase letter
	ErrNoLowercase

	// ErrNoDigit indicates missing required digit
	ErrNoDigit

	// ErrNoSpecial indicates missing required special character
	ErrNoSpecial

	// ErrInHistory indicates password was used recently
	ErrInHistory

	// ErrTooSoon indicates password change attempted before MinAge
	ErrTooSoon
)

// DefaultPolicy returns a sensible default password policy.
func DefaultPolicy() *Policy {
	return &Policy{
		Enabled:           true,
		MinLength:         8,
		MaxLength:         128,
		RequireUppercase:  true,
		RequireLowercase:  true,
		RequireDigit:      true,
		RequireSpecial:    false,
		MaxAge:            90 * 24 * time.Hour, // 90 days
		MinAge:            0,
		HistoryCount:      5,
		MaxFailures:       5,
		LockoutDuration:   15 * time.Minute,
		AllowUserChange:   true,
		MustChangeOnReset: true,
	}
}

// DisabledPolicy returns a policy with all enforcement disabled.
func DisabledPolicy() *Policy {
	return &Policy{
		Enabled:         false,
		MinLength:       0,
		MaxLength:       0,
		AllowUserChange: true,
	}
}

// Validate checks if a password meets the policy requirements.
// Returns nil if the password is valid, or a ValidationError describing the failure.
func (p *Policy) Validate(password string) error {
	if !p.Enabled {
		return nil
	}

	return firstError(append(p.lengthErrors(password), p.characterErrors(password)...))
}

// firstError returns the first error of the list, or nil.
func firstError(errs []ValidationError) error {
	if len(errs) == 0 {
		return nil
	}
	return &errs[0]
}

// lengthErrors returns the length requirements that the password breaks.
func (p *Policy) lengthErrors(password string) []ValidationError {
	var errs []ValidationError
	if p.MinLength > 0 && len(password) < p.MinLength {
		errs = append(errs, ValidationError{Code: ErrTooShort, Message: "password is too short"})
	}
	if p.MaxLength > 0 && len(password) > p.MaxLength {
		errs = append(errs, ValidationError{Code: ErrTooLong, Message: "password is too long"})
	}
	return errs
}

// characterErrors returns the character classes that the policy requires and the
// password does not have.
func (p *Policy) characterErrors(password string) []ValidationError {
	var errs []ValidationError
	for _, class := range []struct {
		required bool
		contains func(rune) bool
		missing  ValidationError
	}{
		{p.RequireUppercase, unicode.IsUpper, ValidationError{ErrNoUppercase, "password must contain at least one uppercase letter"}},
		{p.RequireLowercase, unicode.IsLower, ValidationError{ErrNoLowercase, "password must contain at least one lowercase letter"}},
		{p.RequireDigit, unicode.IsDigit, ValidationError{ErrNoDigit, "password must contain at least one digit"}},
		{p.RequireSpecial, isSpecialChar, ValidationError{ErrNoSpecial, "password must contain at least one special character"}},
	} {
		if class.required && !strings.ContainsFunc(password, class.contains) {
			errs = append(errs, class.missing)
		}
	}
	return errs
}

// IsExpired checks if a password has expired based on the last change time.
func (p *Policy) IsExpired(lastChanged time.Time) bool {
	if !p.Enabled || p.MaxAge == 0 {
		return false
	}
	return time.Since(lastChanged) > p.MaxAge
}

// CanChange checks if enough time has passed since the last password change.
func (p *Policy) CanChange(lastChanged time.Time) bool {
	if !p.Enabled || p.MinAge == 0 {
		return true
	}
	return time.Since(lastChanged) >= p.MinAge
}

// IsLockedOut checks if an account should be locked based on failure count and time.
func (p *Policy) IsLockedOut(failureCount int, lastFailure time.Time) bool {
	if !p.Enabled || p.MaxFailures == 0 {
		return false
	}

	if failureCount < p.MaxFailures {
		return false
	}

	// Check if lockout duration has passed
	if p.LockoutDuration > 0 && time.Since(lastFailure) > p.LockoutDuration {
		return false
	}

	return true
}

// Clone creates a deep copy of the policy.
func (p *Policy) Clone() *Policy {
	if p == nil {
		return nil
	}
	clone := *p
	return &clone
}

// Merge applies non-zero values from another policy to this one.
// This is useful for applying per-user overrides to a global policy.
// Note: Boolean fields from the override are only applied if they are true,
// since Go cannot distinguish between "not set" and "set to false".
func (p *Policy) Merge(override *Policy) *Policy {
	if override == nil {
		return p.Clone()
	}

	result := p.Clone()

	// A flag can only be switched on. A user policy can add requirements but not
	// remove them.
	mergeFlag(&result.Enabled, override.Enabled)
	mergeFlag(&result.RequireUppercase, override.RequireUppercase)
	mergeFlag(&result.RequireLowercase, override.RequireLowercase)
	mergeFlag(&result.RequireDigit, override.RequireDigit)
	mergeFlag(&result.RequireSpecial, override.RequireSpecial)
	mergeFlag(&result.AllowUserChange, override.AllowUserChange)
	mergeFlag(&result.MustChangeOnReset, override.MustChangeOnReset)

	mergeLimit(&result.MinLength, override.MinLength)
	mergeLimit(&result.MaxLength, override.MaxLength)
	mergeLimit(&result.MaxAge, override.MaxAge)
	mergeLimit(&result.MinAge, override.MinAge)
	mergeLimit(&result.HistoryCount, override.HistoryCount)
	mergeLimit(&result.MaxFailures, override.MaxFailures)
	mergeLimit(&result.LockoutDuration, override.LockoutDuration)

	return result
}

func mergeFlag(target *bool, override bool) {
	if override {
		*target = true
	}
}

// mergeLimit replaces the limit when the override is set, which means positive.
func mergeLimit[T int | time.Duration](target *T, override T) {
	if override > 0 {
		*target = override
	}
}

// isSpecialChar checks if a rune is a special character.
func isSpecialChar(r rune) bool {
	specialChars := "!@#$%^&*()_+-=[]{}|;':\",./<>?`~"
	return strings.ContainsRune(specialChars, r)
}

// PolicyAttribute represents LDAP password policy attributes stored on entries.
type PolicyAttribute string

const (
	// AttrPwdPolicySubentry is the DN of the applicable password policy
	AttrPwdPolicySubentry PolicyAttribute = "pwdPolicySubentry" // #nosec G101 -- LDAP attribute name, not a credential

	// AttrPwdChangedTime is the timestamp of the last password change
	AttrPwdChangedTime PolicyAttribute = "pwdChangedTime"

	// AttrPwdAccountLockedTime is the timestamp when the account was locked
	AttrPwdAccountLockedTime PolicyAttribute = "pwdAccountLockedTime"

	// AttrPwdFailureTime contains timestamps of failed authentication attempts
	AttrPwdFailureTime PolicyAttribute = "pwdFailureTime"

	// AttrPwdHistory contains hashes of previous passwords
	AttrPwdHistory PolicyAttribute = "pwdHistory"

	// AttrPwdGraceUseTime contains timestamps of grace login uses
	AttrPwdGraceUseTime PolicyAttribute = "pwdGraceUseTime"

	// AttrPwdReset indicates the password was reset by an administrator
	AttrPwdReset PolicyAttribute = "pwdReset"

	// AttrPwdMustChange indicates the user must change password on next login
	AttrPwdMustChange PolicyAttribute = "pwdMustChange"
)

// String returns the string representation of the policy attribute.
func (a PolicyAttribute) String() string {
	return string(a)
}

// AllPolicyAttributes returns all defined password policy attributes.
func AllPolicyAttributes() []PolicyAttribute {
	return []PolicyAttribute{
		AttrPwdPolicySubentry,
		AttrPwdChangedTime,
		AttrPwdAccountLockedTime,
		AttrPwdFailureTime,
		AttrPwdHistory,
		AttrPwdGraceUseTime,
		AttrPwdReset,
		AttrPwdMustChange,
	}
}
