package backend

import (
	"fmt"
	"slices"
	"strings"
	"testing"

	"github.com/KilimcininKorOglu/oba/internal/password"
	"github.com/KilimcininKorOglu/oba/internal/server"
	"github.com/KilimcininKorOglu/oba/internal/testutil"
)

func storedPasswords(t *testing.T, b *ObaBackend, dn string) []string {
	t.Helper()
	return testutil.Must(b.getEntry(normalizeDN(dn)))(t).GetAttribute(PasswordAttribute)
}

func checkHashed(t *testing.T, values []string, count int) {
	t.Helper()
	testutil.Equal(t, "stored passwords", len(values), count)
	for _, value := range values {
		if !strings.HasPrefix(value, "{PBKDF2-SHA512}") {
			t.Errorf("stored password = %q, want a PBKDF2-SHA512 hash", value)
		}
	}
}

func modifyPassword(b *ObaBackend, kind ModificationType, values ...string) error {
	return b.Modify(testAliceDN, []Modification{{Type: kind, Attribute: "userPassword", Values: values}})
}

// docs/security.md: passwords are never stored in plain text.
func TestPasswordsAreStoredAsHashes(t *testing.T) {
	b := newDirectory(t)
	testutil.NoError(t, b.Add(newUser(testCarolDN, "carol")))
	checkHashed(t, storedPasswords(t, b, testCarolDN), 1)
	testutil.NoError(t, b.Bind(testCarolDN, testUserPW))

	testutil.NoError(t, modifyPassword(b, ModReplace, "Replaced-1"))
	checkHashed(t, storedPasswords(t, b, testAliceDN), 1)
	testutil.NoError(t, b.Bind(testAliceDN, "Replaced-1"))
	if err := b.Bind(testAliceDN, testUserPW); err == nil {
		t.Error("the old password still logs in")
	}

	testutil.NoError(t, modifyPassword(b, ModAdd, "Second-2"))
	checkHashed(t, storedPasswords(t, b, testAliceDN), 2)
	testutil.NoError(t, b.Bind(testAliceDN, "Replaced-1"))
	testutil.NoError(t, b.Bind(testAliceDN, "Second-2"))
}

// A client deletes a password by its plain value (RFC 3062 calls this the old
// password), although the directory keeps only the hash.
func TestDeletePasswordByValue(t *testing.T) {
	b := newDirectory(t)
	testutil.NoError(t, modifyPassword(b, ModAdd, "Second-2"))

	testutil.NoError(t, modifyPassword(b, ModDelete, testUserPW))
	checkHashed(t, storedPasswords(t, b, testAliceDN), 1)
	testutil.NoError(t, b.Bind(testAliceDN, "Second-2"))
	if err := b.Bind(testAliceDN, testUserPW); err == nil {
		t.Error("the deleted password still logs in")
	}
}

// otherPasswordNames describe the type userPassword too: RFC 4512, 2.5 allows
// options and the OID, which RFC 4519, 2.41 sets.
var otherPasswordNames = []string{"userPassword;x-old", "2.5.4.35", "2.5.4.35;x-old"}

func TestPasswordUnderOtherNamesIsHashed(t *testing.T) {
	b := newDirectory(t)
	for i, name := range otherPasswordNames {
		stored := testutil.Must(b.storedName(name))(t)
		testutil.NoError(t, b.Modify(testAliceDN, []Modification{change(ModReplace, name)}))
		for _, kind := range []ModificationType{ModAdd, ModReplace} {
			testutil.NoError(t, b.Modify(testAliceDN, []Modification{change(kind, name, "Other-3")}))
			checkHashed(t, testutil.Must(b.getEntry(testAliceDN))(t).GetAttribute(stored), 1)
		}
		user := newUser(fmt.Sprintf("uid=new%d,ou=users,dc=example,dc=com", i), fmt.Sprintf("new%d", i))
		user.DeleteAttribute("userPassword")
		user.SetAttribute(name, "Other-3")
		testutil.NoError(t, b.Add(user))
		checkHashed(t, testutil.Must(b.getEntry(user.DN))(t).GetAttribute(stored), 1)

		testutil.NoError(t, b.Modify(testAliceDN, []Modification{change(ModDelete, name, "Other-3")}))
		testutil.Equal(t, name+" after the delete", testutil.Must(b.getEntry(testAliceDN))(t).HasAttribute(stored), false)
	}
}

func TestImportedHashIsKept(t *testing.T) {
	b := newDirectory(t)
	hash := testutil.Must(server.HashPassword("Imported-1", server.SchemeSSHA512))(t)
	testutil.NoError(t, modifyPassword(b, ModReplace, hash))
	if got := storedPasswords(t, b, testAliceDN); !slices.Equal(got, []string{hash}) {
		t.Errorf("stored passwords = %v, want the imported hash", got)
	}
	testutil.NoError(t, b.Bind(testAliceDN, "Imported-1"))
}

// Nobody could log in with an empty value or a hash of an unknown scheme.
func TestUnusablePasswordIsRefused(t *testing.T) {
	b := newDirectory(t)
	before := storedPasswords(t, b, testAliceDN)
	for _, value := range []string{"", "{SSHA}W6ph5Mm5Pz8GgiULbPgzG37mj9g="} {
		for _, kind := range []ModificationType{ModAdd, ModReplace} {
			if err := modifyPassword(b, kind, value); err == nil {
				t.Errorf("%s %q succeeded", kind, value)
			}
		}
		user := newUser("uid=carol,ou=users,dc=example,dc=com", "carol")
		user.SetAttribute("userPassword", value)
		if err := b.Add(user); err == nil {
			t.Errorf("add with password %q succeeded", value)
		}
		testutil.Equal(t, "carol exists", testutil.Must(b.GetEntry(user.DN))(t) != nil, false)
	}
	if after := storedPasswords(t, b, testAliceDN); !slices.Equal(after, before) {
		t.Errorf("stored passwords = %v, want them unchanged", after)
	}
}

// docs/configuration.md: the password policy sets the rules for new passwords.
// A hash hides the length of a password, so only the root account can store one.
func TestPasswordPolicyHoldsForWrites(t *testing.T) {
	b := newDirectory(t)
	b.SetPasswordPolicy(&password.Policy{Enabled: true, MinLength: 12, RequireDigit: true})
	before := storedPasswords(t, b, testAliceDN)
	weakHash := testutil.Must(server.HashPassword("a", server.SchemeSSHA512))(t)

	replace := func(bindDN, value string) error {
		return b.ModifyWithBindDN(testAliceDN, []Modification{
			{Type: ModReplace, Attribute: "userPassword", Values: []string{value}},
		}, bindDN)
	}
	for _, value := range []string{"short1", "long-without-digit", "{CLEARTEXT}short1", weakHash} {
		if err := replace(testAliceDN, value); err == nil {
			t.Errorf("password %q was accepted", value)
		}
	}
	user := newUser("uid=carol,ou=users,dc=example,dc=com", "carol")
	user.SetAttribute("userPassword", "short1")
	if err := b.AddWithBindDN(user, testBobDN); err == nil {
		t.Error("add with a short password succeeded")
	}
	testutil.Equal(t, "carol exists", testutil.Must(b.GetEntry(user.DN))(t) != nil, false)
	if after := storedPasswords(t, b, testAliceDN); !slices.Equal(after, before) {
		t.Errorf("stored passwords = %v, want them unchanged", after)
	}

	testutil.NoError(t, replace(testAliceDN, "long-enough-123"))
	testutil.NoError(t, b.Bind(testAliceDN, "long-enough-123"))
	testutil.NoError(t, replace(testRootDN, weakHash))
	testutil.NoError(t, b.Bind(testAliceDN, "a"))
}
