package backend

import (
	"fmt"
	"slices"

	"github.com/KilimcininKorOglu/oba/internal/schema"
)

const (
	usersUnit  = "ou=users"
	groupsUnit = "ou=groups"
)

var (
	userClasses  = []string{"person", "posixAccount"}
	groupClasses = []string{"groupOfNames", "groupOfUniqueNames", "posixGroup"}
)

// checkPlacement checks that a user is below ou=users and a group below
// ou=groups. A class counts with every class that inherits from it.
func checkPlacement(key schema.Key, classes *schema.EntryClasses) error {
	if classes.Has(userClasses...) && !isInUnit(key, usersUnit) {
		return fmt.Errorf("%w: user entries must be under ou=users", ErrInvalidPlacement)
	}
	if classes.Has(groupClasses...) && !isInUnit(key, groupsUnit) {
		return fmt.Errorf("%w: group entries must be under ou=groups", ErrInvalidPlacement)
	}
	return nil
}

// isInUnit tells if the entry is the organizational unit or below one, at any
// level.
func isInUnit(key schema.Key, unit string) bool { return slices.Contains(key.Names(), unit) }
