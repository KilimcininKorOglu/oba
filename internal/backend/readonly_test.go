package backend

import (
	"errors"
	"strings"
	"testing"

	"github.com/KilimcininKorOglu/oba/internal/ldap"
	"github.com/KilimcininKorOglu/oba/internal/testutil"
)

// RFC 4511, 4.7 and RFC 4512, 4.1.2: a client must not set an attribute that is
// marked with NO-USER-MODIFICATION. The root account is a client too.
func TestClientsCannotSetTheAttributesOfTheServer(t *testing.T) {
	for _, name := range []string{
		"entryUUID", "ENTRYUUID", "entryUUID;x-option", "creatorsName", "createTimestamp",
		"modifiersName", "modifyTimestamp", "entryDN", "structuralObjectClass", "2.5.18.3",
	} {
		t.Run(name, func(t *testing.T) {
			b := newDirectory(t)
			root := b.As(testRootDN)
			added := newUser(testCarolDN, "carol")
			added.SetAttribute(name, "forged")
			checkUnchanged(t, b, func() {
				// RFC 4514, 3: the name of an entry has no options.
				base, _, _ := strings.Cut(name, ";")
				for operation, err := range map[string]error{
					"add":     root.Add(added),
					"replace": root.Modify(testAliceDN, []Modification{change(ModReplace, name, "forged")}),
					"delete":  root.Modify(testAliceDN, []Modification{change(ModDelete, name)}),
					"rename":  root.ModifyDN(&ModifyDNRequest{DN: testAliceDN, NewRDN: base + "=forged"}),
				} {
					if !errors.Is(err, ErrReadOnlyAttribute) {
						t.Errorf("%s = %v, want %v", operation, err, ErrReadOnlyAttribute)
					}
				}
			})
		})
	}
	code, _ := LDAPResult(ErrReadOnlyAttribute)
	testutil.Equal(t, "result code", code, ldap.ResultConstraintViolation)
}

// The answer to a user without rights is the same for every attribute.
func TestRightsComeBeforeReadOnlyAttributes(t *testing.T) {
	b := newSecuredDirectory(t)
	checkUnchanged(t, b, func() {
		checkRefused(t, "modify", b.As(testAliceDN).Modify(testBobDN, []Modification{change(ModReplace, "entryUUID", "forged")}))
	})
}
