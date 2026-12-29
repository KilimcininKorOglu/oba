package backend

import (
	"fmt"
	"strings"

	"github.com/KilimcininKorOglu/oba/internal/schema"
)

var (
	userClasses  = []string{"person", "posixAccount"}
	groupClasses = []string{"groupOfNames", "groupOfUniqueNames", "posixGroup"}
)

// checkPlacement checks that a user is below ou=users and a group below
// ou=groups. A class counts with every class that inherits from it.
func checkPlacement(name string, classes *schema.EntryClasses) error {
	dn := normalizeDN(name)
	if dn == "" {
		return ErrInvalidDN
	}
	if classes.Has(userClasses...) && !dnUnderOU(dn, "users") {
		return fmt.Errorf("%w: user entries must be under ou=users", ErrInvalidPlacement)
	}
	if classes.Has(groupClasses...) && !dnUnderOU(dn, "groups") {
		return fmt.Errorf("%w: group entries must be under ou=groups", ErrInvalidPlacement)
	}
	return nil
}

func dnUnderOU(dn, ouName string) bool {
	needle := "ou=" + strings.ToLower(strings.TrimSpace(ouName))
	if dn == needle {
		return true
	}
	if strings.Contains(dn, ","+needle+",") {
		return true
	}
	return strings.HasSuffix(dn, ","+needle)
}
