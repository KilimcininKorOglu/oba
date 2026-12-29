package backend

import "testing"

func TestChooseCanonicalUIDRecord(t *testing.T) {
	carol := []uidValue{{text: "Carol", form: "carol"}}
	records := []*uidRecord{
		{
			dn:        "uid=dup1,ou=users,dc=example,dc=com",
			uids:      carol,
			rdnUID:    uidValue{text: "dup1", form: "dup1"},
			isUsersOU: true,
			isUserObj: true,
		},
		{
			dn:        "uid=carol,ou=users,dc=example,dc=com",
			uids:      carol,
			rdnUID:    uidValue{text: "carol", form: "carol"},
			isUsersOU: true,
			isUserObj: true,
		},
		{
			dn:         "cn=engineering,ou=groups,dc=example,dc=com",
			uids:       carol,
			isGroupsOU: true,
			isGroupObj: true,
		},
	}

	keep := chooseCanonicalUIDRecord(records, "carol")
	if keep == nil {
		t.Fatal("expected canonical record")
	}
	if keep.dn != "uid=carol,ou=users,dc=example,dc=com" {
		t.Fatalf("unexpected canonical dn: %s", keep.dn)
	}
}
