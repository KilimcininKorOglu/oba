// Example password_policy checks passwords against a policy and tells when a
// password expires.
//
// Run with: go run examples/password_policy/main.go
package main

import (
	"fmt"
	"time"

	"github.com/KilimcininKorOglu/oba/internal/password"
)

func main() {
	policy := &password.Policy{
		Enabled:          true,
		MinLength:        8,
		RequireUppercase: true,
		RequireLowercase: true,
		RequireDigit:     true,
		RequireSpecial:   true,
		MaxAge:           90 * 24 * time.Hour,
		HistoryCount:     5,
	}

	fmt.Println("Passwords:")
	for _, candidate := range []string{
		"short",
		"alllowercase",
		"ALLUPPERCASE",
		"NoDigitsHere!",
		"NoSpecial123",
		"Valid@Pass123",
	} {
		if err := policy.Validate(candidate); err != nil {
			fmt.Printf("  %-16s refused: %v\n", candidate, err)
			continue
		}
		fmt.Printf("  %-16s accepted\n", candidate)
	}

	fmt.Println("Age of a password:")
	now := time.Now()
	for _, days := range []int{30, 90, 100} {
		changed := now.AddDate(0, 0, -days)
		fmt.Printf("  %3d days, expired: %t\n", days, policy.IsExpired(changed, now))
	}
}
