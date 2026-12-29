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
	const uuid, when = "597ae2f6-16a6-1027-98f4-d28b5365dc14", "20260101000000Z" // RFC 4530, 2.1
	for name, forged := range map[string]string{
		"entryUUID": uuid, "ENTRYUUID": uuid, "entryUUID;x-option": uuid, "creatorsName": testBobDN, "createTimestamp": when,
		"modifiersName": testBobDN, "modifyTimestamp": when, "entryDN": testBobDN, "structuralObjectClass": "person", "2.5.18.3": testBobDN,
	} {
		t.Run(name, func(t *testing.T) {
			b := newDirectory(t)
			root := b.As(testRootDN)
			added := newUser(testCarolDN, "carol")
			added.SetAttribute(name, forged)
			checkUnchanged(t, b, func() {
				// RFC 4514, 3: the name of an entry has no options.
				base, _, _ := strings.Cut(name, ";")
				for operation, err := range map[string]error{
					"add":     root.Add(added),
					"replace": root.Modify(testAliceDN, []Modification{change(ModReplace, name, forged)}),
					"delete":  root.Modify(testAliceDN, []Modification{change(ModDelete, name)}),
					"rename": root.ModifyDN(&ModifyDNRequest{
						DN: testAliceDN, NewRDN: base + "=" + strings.ReplaceAll(forged, ",", `\,`),
					}),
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
