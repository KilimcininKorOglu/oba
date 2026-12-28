package backend

import (
	"errors"
	"testing"

	"github.com/KilimcininKorOglu/oba/internal/storage"
	"github.com/KilimcininKorOglu/oba/internal/storage/engine"
)

// TestRefusedModifyDNEndsTransaction checks that a refused rename leaves no
// open transaction behind: an open one keeps old versions alive forever.
func TestRefusedModifyDNEndsTransaction(t *testing.T) {
	db, err := engine.Open(t.TempDir(), storage.DefaultEngineOptions())
	if err != nil {
		t.Fatalf("open: %v", err)
	}
	t.Cleanup(func() {
		if err := db.Close(); err != nil {
			t.Errorf("close: %v", err)
		}
	})

	b := NewBackend(db, nil)
	const userDN = "uid=alice,ou=users,dc=example,dc=com"
	for dn, class := range map[string]string{
		"ou=groups,dc=example,dc=com": "organizationalUnit",
		userDN:                        "inetOrgPerson",
	} {
		entry := NewEntry(dn)
		entry.SetAttribute("objectclass", class)
		if err := b.Add(entry); err != nil {
			t.Fatalf("add %s: %v", dn, err)
		}
	}

	err = b.ModifyDN(&ModifyDNRequest{
		DN:          userDN,
		NewRDN:      "uid=alice",
		NewSuperior: "ou=groups,dc=example,dc=com",
	})
	if !errors.Is(err, ErrInvalidPlacement) {
		t.Fatalf("ModifyDN error = %v, want ErrInvalidPlacement", err)
	}

	if n := db.Stats().ActiveTransactions; n != 0 {
		t.Errorf("%d transactions still open after the refusal", n)
	}
	if entry, err := b.GetEntry(userDN); err != nil || entry == nil {
		t.Errorf("entry after the refusal = %v, %v; want it unchanged", entry, err)
	}
}
