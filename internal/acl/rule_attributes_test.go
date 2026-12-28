package acl

import (
	"testing"

	"github.com/KilimcininKorOglu/oba/internal/testutil"
)

// Attribute names are case insensitive (RFC 4512, 2.5), and an option belongs
// to the attribute it follows.
func TestRuleAttributesIgnoreCaseAndOptions(t *testing.T) {
	e := evaluatorOf(
		NewACL(usersDN, "*", Read).WithAttributes("userPassword").WithDeny(true),
		NewACL(usersDN, "*", Read),
	)
	for attr, want := range map[string]bool{
		"userpassword":        false,
		"USERPASSWORD":        false,
		"userPassword;x-test": false,
		"mail":                true,
	} {
		ctx := NewAccessContext(aliceDN, aliceDN, Read)
		testutil.Equal(t, attr, e.CheckAttributeAccess(ctx, attr), want)
	}
}

// A rule that denies one attribute leaves the rest of the entry accessible.
func TestAttributeDenyKeepsTheEntryAccessible(t *testing.T) {
	e := evaluatorOf(
		NewACL(usersDN, "*", Read|Search).WithAttributes("userPassword").WithDeny(true),
		NewACL(usersDN, "*", Read|Search),
	)
	testutil.Equal(t, "read entry", e.CanRead(aliceDN, aliceDN), true)
	testutil.Equal(t, "search entry", e.CanSearch(aliceDN, aliceDN), true)
}
