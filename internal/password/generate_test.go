package password

import (
	"testing"

	"github.com/KilimcininKorOglu/oba/internal/testutil"
)

// The administrator sets the policy, so a password that the server makes must
// meet it too.
func TestGeneratedPasswordMeetsThePolicy(t *testing.T) {
	strict := &Policy{
		Enabled: true, MinLength: 24,
		RequireUppercase: true, RequireLowercase: true, RequireDigit: true, RequireSpecial: true,
	}
	seen := make(map[string]bool)
	for range 200 {
		password := testutil.Must(strict.Generate())(t)
		testutil.NoError(t, strict.Validate(password))
		if seen[password] {
			t.Fatalf("the password %q came twice", password)
		}
		seen[password] = true
	}
	if password := testutil.Must(DisabledPolicy().Generate())(t); len(password) < 16 {
		t.Errorf("password without a policy = %q, want 16 characters or more", password)
	}
}
