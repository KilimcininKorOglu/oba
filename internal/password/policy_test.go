package password

import (
	"errors"
	"testing"
	"time"

	"github.com/KilimcininKorOglu/oba/internal/testutil"
)

func TestPolicyValidate(t *testing.T) {
	all := Policy{
		Enabled: true, MinLength: 8,
		RequireUppercase: true, RequireLowercase: true, RequireDigit: true, RequireSpecial: true,
	}
	off := all
	off.Enabled = false
	for _, tt := range []struct {
		name     string
		policy   Policy
		password string
		want     ValidationErrorCode // 0 means that the password is accepted.
	}{
		{"zero policy", Policy{}, "", 0},
		{"policy that is off", off, "", 0},
		{"below the minimum length", Policy{Enabled: true, MinLength: 8}, "seven77", ErrTooShort},
		{"minimum length", Policy{Enabled: true, MinLength: 8}, "exactly8", 0},
		{"no uppercase letter", Policy{Enabled: true, RequireUppercase: true}, "lowercase123", ErrNoUppercase},
		{"no lowercase letter", Policy{Enabled: true, RequireLowercase: true}, "UPPERCASE123", ErrNoLowercase},
		{"no digit", Policy{Enabled: true, RequireDigit: true}, "NoDigitsHere", ErrNoDigit},
		{"no special character", Policy{Enabled: true, RequireSpecial: true}, "NoSpecial123", ErrNoSpecial},
		{"all rules", all, "ValidPass123!", 0},
	} {
		t.Run(tt.name, func(t *testing.T) {
			err := tt.policy.Validate(tt.password)
			if tt.want == 0 {
				testutil.NoError(t, err)
				return
			}
			broken, ok := errors.AsType[*ValidationError](err)
			if !ok {
				t.Fatalf("error = %v, want a ValidationError", err)
			}
			testutil.Equal(t, "rule", broken.Code, tt.want)
		})
	}
}

func TestPolicyIsExpired(t *testing.T) {
	const day = 24 * time.Hour
	changed := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	for _, tt := range []struct {
		name   string
		policy Policy
		age    time.Duration
		want   bool
	}{
		{"policy that is off", Policy{MaxAge: 90 * day}, 365 * day, false},
		{"no maximum age", Policy{Enabled: true}, 365 * day, false},
		{"last moment", Policy{Enabled: true, MaxAge: 90 * day}, 90 * day, false},
		{"one second later", Policy{Enabled: true, MaxAge: 90 * day}, 90*day + time.Second, true},
	} {
		t.Run(tt.name, func(t *testing.T) {
			testutil.Equal(t, "expired", tt.policy.IsExpired(changed, changed.Add(tt.age)), tt.want)
		})
	}
}

func TestSpecialCharacters(t *testing.T) {
	policy := &Policy{Enabled: true, RequireSpecial: true}
	for _, special := range "!@#$%^&*()_+-=[]{}|;':\",./<>?`~" {
		if err := policy.Validate("Password" + string(special)); err != nil {
			t.Errorf("password with %q: %v", special, err)
		}
	}
}
