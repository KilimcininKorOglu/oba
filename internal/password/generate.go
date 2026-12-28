package password

import (
	"crypto/rand"
	"math/big"
)

const (
	// generatedLength gives a generated password about 98 bits of randomness.
	generatedLength     = 16
	generatedCharacters = "abcdefghijklmnopqrstuvwxyzABCDEFGHIJKLMNOPQRSTUVWXYZ0123456789!@#$%^&*"
)

// Generate returns a random password that meets the policy.
func (p *Policy) Generate() (string, error) {
	password := make([]byte, max(generatedLength, p.MinLength))
	for {
		for i := range password {
			n, err := rand.Int(rand.Reader, big.NewInt(int64(len(generatedCharacters))))
			if err != nil {
				return "", err
			}
			password[i] = generatedCharacters[n.Int64()]
		}
		// A password without one of the required characters is rare, so a few
		// attempts are enough.
		if len(p.characterErrors(string(password))) == 0 {
			return string(password), nil
		}
	}
}
