package password

import (
	"strings"
	"time"
	"unicode"
)

// Policy is the rules for the passwords of the users. The zero value has none.
type Policy struct {
	Enabled bool // Without it no other field has an effect.

	MinLength        int // In bytes. 0 allows every length.
	RequireUppercase bool
	RequireLowercase bool
	RequireDigit     bool
	RequireSpecial   bool

	MaxAge       time.Duration // How long a password is valid. 0 means for ever.
	HistoryCount int           // How many old passwords a user cannot take again
}

// ValidationError tells which rule a password breaks.
type ValidationError struct {
	Code    ValidationErrorCode
	Message string
}

// Error implements the error interface.
func (e *ValidationError) Error() string {
	return e.Message
}

// ValidationErrorCode names a rule of the policy.
type ValidationErrorCode int

// The rules that a password can break.
const (
	ErrTooShort ValidationErrorCode = iota + 1
	ErrNoUppercase
	ErrNoLowercase
	ErrNoDigit
	ErrNoSpecial
)

// Validate returns a ValidationError for the first rule that the password breaks.
func (p *Policy) Validate(password string) error {
	if !p.Enabled {
		return nil
	}
	if len(password) < p.MinLength {
		return &ValidationError{Code: ErrTooShort, Message: "password is too short"}
	}
	if errs := p.characterErrors(password); len(errs) > 0 {
		return &errs[0]
	}
	return nil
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

// IsExpired tells if a password that was set at the time changed is too old now.
func (p *Policy) IsExpired(changed, now time.Time) bool {
	return p.Enabled && p.MaxAge > 0 && now.Sub(changed) > p.MaxAge
}

func isSpecialChar(r rune) bool {
	return strings.ContainsRune("!@#$%^&*()_+-=[]{}|;':\",./<>?`~", r)
}
