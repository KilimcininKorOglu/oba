package backend

import (
	"errors"
	"fmt"
	"slices"

	"github.com/KilimcininKorOglu/oba/internal/storage/radix"
)

// ErrNotAllowedOnRDN is returned when a change would remove a value that names
// the entry.
var ErrNotAllowedOnRDN = errors.New("backend: the value names the entry, only a rename can remove it")

// namingValues returns the attribute values that name the entry dn.
func namingValues(dn string) ([]radix.AttributeValue, error) {
	rdn, err := radix.GetRDN(dn)
	if err != nil {
		return nil, ErrInvalidDN
	}
	values, err := radix.ParseRDN(rdn)
	if err != nil {
		return nil, ErrInvalidDN
	}
	return values, nil
}

// holds tells if the entry has the value. The database finds a name in any case,
// so the case of a naming value does not count for any attribute type.
func holds(entry *Entry, value radix.AttributeValue) bool {
	return slices.ContainsFunc(entry.GetAttribute(value.Type), func(stored string) bool {
		return foldText(stored) == foldText(value.Value)
	})
}

// checkNaming reports a naming value that before has and after does not.
func checkNaming(before, after *Entry) error {
	values, err := namingValues(before.DN)
	if err != nil {
		return err
	}
	for _, value := range values {
		if holds(before, value) && !holds(after, value) {
			return fmt.Errorf("%w: %s", ErrNotAllowedOnRDN, value.Type)
		}
	}
	return nil
}
