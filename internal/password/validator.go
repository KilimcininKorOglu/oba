// Package password provides password policy configuration and validation
// for the Oba LDAP server.
package password

// Validator provides password complexity validation against a policy.
// It wraps a Policy and provides additional validation capabilities
// including password history checking.
type Validator struct {
	policy *Policy
}

// NewValidator creates a new password validator with the given policy.
// If policy is nil, a default policy is used.
func NewValidator(policy *Policy) *Validator {
	if policy == nil {
		policy = DefaultPolicy()
	}
	return &Validator{
		policy: policy.Clone(),
	}
}

// Validate checks if a password meets all policy requirements.
// Returns nil if the password is valid, or a ValidationError describing the failure.
func (v *Validator) Validate(password string) error {
	return v.policy.Validate(password)
}

// ValidateWithHistory checks if a password meets policy requirements
// and is not in the provided password history.
// The history parameter should contain hashed passwords from previous uses.
// The hashFunc parameter is used to hash the new password for comparison.
func (v *Validator) ValidateWithHistory(password string, history []string, hashFunc func(string) string) error {
	// First validate against basic policy requirements
	if err := v.Validate(password); err != nil {
		return err
	}

	// Check password history if enabled
	if v.policy.HistoryCount > 0 && len(history) > 0 && hashFunc != nil {
		hashedPassword := hashFunc(password)

		// Only check up to HistoryCount entries
		checkCount := len(history)
		if checkCount > v.policy.HistoryCount {
			checkCount = v.policy.HistoryCount
		}

		for i := 0; i < checkCount; i++ {
			if history[i] == hashedPassword {
				return &ValidationError{
					Code:    ErrInHistory,
					Message: "password was used recently",
				}
			}
		}
	}

	return nil
}

// Policy returns a copy of the validator's policy.
func (v *Validator) Policy() *Policy {
	return v.policy.Clone()
}

// SetPolicy updates the validator's policy.
// If policy is nil, a default policy is used.
func (v *Validator) SetPolicy(policy *Policy) {
	if policy == nil {
		v.policy = DefaultPolicy()
		return
	}
	v.policy = policy.Clone()
}

// IsEnabled returns whether password validation is enabled.
func (v *Validator) IsEnabled() bool {
	return v.policy.Enabled
}

// MinLength returns the minimum required password length.
func (v *Validator) MinLength() int {
	return v.policy.MinLength
}

// MaxLength returns the maximum allowed password length.
func (v *Validator) MaxLength() int {
	return v.policy.MaxLength
}

// RequiresUppercase returns whether uppercase letters are required.
func (v *Validator) RequiresUppercase() bool {
	return v.policy.RequireUppercase
}

// RequiresLowercase returns whether lowercase letters are required.
func (v *Validator) RequiresLowercase() bool {
	return v.policy.RequireLowercase
}

// RequiresDigit returns whether digits are required.
func (v *Validator) RequiresDigit() bool {
	return v.policy.RequireDigit
}

// RequiresSpecial returns whether special characters are required.
func (v *Validator) RequiresSpecial() bool {
	return v.policy.RequireSpecial
}

// HistoryCount returns the number of previous passwords to check.
func (v *Validator) HistoryCount() int {
	return v.policy.HistoryCount
}

// CheckLength validates only the password length requirements.
// Returns nil if length is valid, or a ValidationError if not.
func (v *Validator) CheckLength(password string) error {
	if !v.policy.Enabled {
		return nil
	}

	return firstError(v.policy.lengthErrors(password))
}

// CheckCharacterClasses validates only the character class requirements.
// Returns nil if all required character classes are present, or a ValidationError if not.
func (v *Validator) CheckCharacterClasses(password string) error {
	if !v.policy.Enabled {
		return nil
	}

	return firstError(v.policy.characterErrors(password))
}

// GetAllErrors returns all validation errors for a password.
// Unlike Validate which returns on the first error, this method
// collects all validation failures for comprehensive feedback.
func (v *Validator) GetAllErrors(password string) []ValidationError {
	if !v.policy.Enabled {
		return nil
	}

	return append(v.policy.lengthErrors(password), v.policy.characterErrors(password)...)
}
