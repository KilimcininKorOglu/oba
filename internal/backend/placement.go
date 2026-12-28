package backend

import (
	"fmt"
	"strings"
)

var userObjectClasses = map[string]struct{}{
	"person":               {},
	"organizationalperson": {},
	"inetorgperson":        {},
	"user":                 {},
	"posixaccount":         {},
}

var groupObjectClasses = map[string]struct{}{
	"group":              {},
	"groupofnames":       {},
	"groupofuniquenames": {},
	"posixgroup":         {},
}

func validateEntryPlacement(entry *Entry) error {
	if entry == nil {
		return ErrInvalidEntry
	}

	dn := normalizeDN(entry.DN)
	if dn == "" {
		return ErrInvalidDN
	}

	objectClasses := getObjectClasses(entry)
	if containsClass(objectClasses, userObjectClasses) && !dnUnderOU(dn, "users") {
		return fmt.Errorf("%w: user entries must be under ou=users", ErrInvalidPlacement)
	}
	if containsClass(objectClasses, groupObjectClasses) && !dnUnderOU(dn, "groups") {
		return fmt.Errorf("%w: group entries must be under ou=groups", ErrInvalidPlacement)
	}

	return nil
}

// containsClass reports whether one of the object classes is in set.
func containsClass(objectClasses []string, set map[string]struct{}) bool {
	for _, oc := range objectClasses {
		if _, ok := set[strings.ToLower(strings.TrimSpace(oc))]; ok {
			return true
		}
	}
	return false
}

func getObjectClasses(entry *Entry) []string {
	if entry == nil || entry.Attributes == nil {
		return nil
	}
	for name, values := range entry.Attributes {
		if strings.EqualFold(name, "objectclass") {
			return values
		}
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
