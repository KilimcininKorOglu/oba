package backend

import (
	"errors"
	"slices"
	"testing"

	"github.com/KilimcininKorOglu/oba/internal/acl"
	"github.com/KilimcininKorOglu/oba/internal/testutil"
)

func checkValues(t *testing.T, b *ObaBackend, dn, attribute string, want ...string) {
	t.Helper()
	got := slices.Sorted(slices.Values(testutil.Must(b.getEntry(dn))(t).GetAttribute(attribute)))
	if !slices.Equal(got, slices.Sorted(slices.Values(want))) {
		t.Errorf("%s of %s = %q, want %q", attribute, dn, got, want)
	}
}

func device(dn string) *Entry {
	entry := NewEntry(dn)
	entry.SetAttribute("objectClass", "device")
	return entry
}

// RFC 4511, 4.7: the attributes of the request make up the entry along with those
// from the RDN.
func TestAddTakesTheValuesOfTheName(t *testing.T) {
	b := newDirectory(t)
	testutil.NoError(t, b.Add(device(`CN=Big\, Box+serialNumber=A1,`+testBaseDN)))
	stored := `cn=big\, box+serialnumber=a1,` + testBaseDN
	checkValues(t, b, stored, "cn", "Big, Box")
	checkValues(t, b, stored, "serialNumber", "A1")

	given := device("cn=printer," + testBaseDN)
	given.SetAttribute("cn", "PRINTER", "Laser")
	testutil.NoError(t, b.Add(given))
	checkValues(t, b, given.DN, "cn", "PRINTER", "Laser")
}

// RFC 4518 and RFC 3454, B.2: the Turkish letter keeps its dot, so the words differ.
func TestAddKeepsTurkishSpelling(t *testing.T) {
	b := newDirectory(t)
	city := NewEntry("l=istanbul," + testBaseDN)
	city.SetAttribute("objectClass", "locality")
	city.SetAttribute("l", "istanbul", "İstanbul")
	testutil.NoError(t, b.Add(city))
	checkValues(t, b, city.DN, "l", "istanbul", "İstanbul")
}

func TestAddJoinsTheSpellingsOfAnAttribute(t *testing.T) {
	b := newDirectory(t)
	entry := device("cn=box," + testBaseDN)
	entry.Attributes = map[string][]string{"objectClass": {"device"}, "description": {"one"}, "DESCRIPTION": {"two"}}
	testutil.NoError(t, b.Add(entry))
	checkValues(t, b, entry.DN, "description", "one", "two")
}

func TestAddRefusesWrongValues(t *testing.T) {
	double := device("cn=box," + testBaseDN)
	double.SetAttribute("description", "One", "one")
	for name, tt := range map[string]struct {
		entry *Entry
		want  error
	}{
		"a value twice":             {double, ErrValueExists},
		"a password in the name":    {device("userPassword=secret," + testBaseDN), ErrPasswordRefused},
		"a name without all values": {device("cn=box+," + testBaseDN), ErrInvalidDN},
	} {
		t.Run(name, func(t *testing.T) {
			b := newDirectory(t)
			checkUnchanged(t, b, func() {
				if err := b.Add(tt.entry); !errors.Is(err, tt.want) {
					t.Errorf("Add() = %v, want %v", err, tt.want)
				}
			})
		})
	}
}

// The name gives an attribute that the user may not add.
func TestAddNeedsTheRightForTheNamingAttribute(t *testing.T) {
	b := newSecuredDirectory(t, acl.NewACL(testBaseDN, testAliceDN, acl.Add).WithAttributes("objectClass", "cn"))
	alice := b.As(testAliceDN)
	checkUnchanged(t, b, func() {
		checkRefused(t, "add", alice.Add(device("serialNumber=a1,"+testBaseDN)))
	})
	testutil.NoError(t, alice.Add(device("cn=box,"+testBaseDN)))
}

// RFC 4511, 4.9: the values of the new RDN join the entry. deleteoldrdn removes
// those of the old RDN, but not one that the new RDN has too.
func TestRenameChangesTheNamingValues(t *testing.T) {
	for name, tt := range map[string]struct {
		dn, newRDN, newDN string
		deleteOld         bool
		cn, serial        []string
	}{
		"delete the old value in any case": {"cn=Box", "cn=Crate", "cn=crate", true, []string{"Crate"}, nil},
		"keep the old value":               {"cn=Box", "cn=Crate", "cn=crate", false, []string{"Box", "Crate"}, nil},
		"only the case changes":            {"cn=Box", "cn=BOX", "cn=box", true, []string{"BOX"}, nil},
		"one of two values stays":          {"cn=Box+serialNumber=A1", "cn=Box", "cn=box", true, []string{"Box"}, nil},
		"a second value joins":             {"cn=Box", "cn=Box+serialNumber=A1", "cn=box+serialnumber=a1", true, []string{"Box"}, []string{"A1"}},
		"an escaped comma":                 {"cn=Box", `cn=Big\, Box`, `cn=big\, box`, true, []string{"Big, Box"}, nil},
	} {
		t.Run(name, func(t *testing.T) {
			b := newDirectory(t)
			testutil.NoError(t, b.Add(device(tt.dn+","+testBaseDN)))
			testutil.NoError(t, b.As(testRootDN).ModifyDN(&ModifyDNRequest{
				DN: tt.dn + "," + testBaseDN, NewRDN: tt.newRDN, DeleteOldRDN: tt.deleteOld,
			}))
			newDN := tt.newDN + "," + testBaseDN
			checkValues(t, b, newDN, "cn", tt.cn...)
			checkValues(t, b, newDN, "serialNumber", tt.serial...)
			checkValues(t, b, newDN, "entryDN", newDN)
			checkValues(t, b, newDN, "modifiersName", testRootDN)
		})
	}
}

func TestRenameRefusesAPasswordAsName(t *testing.T) {
	b := newDirectory(t)
	for _, name := range []string{"userPassword", "2.5.4.35"} {
		checkUnchanged(t, b, func() {
			err := b.ModifyDN(&ModifyDNRequest{DN: testAliceDN, NewRDN: name + "=secret"})
			if !errors.Is(err, ErrPasswordRefused) {
				t.Errorf("ModifyDN() to %s = %v, want %v", name, err, ErrPasswordRefused)
			}
		})
	}
}
