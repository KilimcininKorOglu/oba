package backend

import (
	"errors"
	"testing"

	"github.com/KilimcininKorOglu/oba/internal/testutil"
)

// TestRefusedModifyDNEndsTransaction checks that a refused rename leaves no
// open transaction behind: an open one keeps old versions alive forever.
func TestRefusedModifyDNEndsTransaction(t *testing.T) {
	b := newDirectory(t)
	checkUnchanged(t, b, func() {
		err := b.ModifyDN(&ModifyDNRequest{
			DN:          testAliceDN,
			NewRDN:      "uid=alice",
			NewSuperior: "ou=groups,dc=example,dc=com",
		})
		if !errors.Is(err, ErrInvalidPlacement) {
			t.Errorf("ModifyDN error = %v, want ErrInvalidPlacement", err)
		}
	})
	testutil.Equal(t, "open transactions after the refusal", b.Stats().ActiveTransactions, 0)
}
