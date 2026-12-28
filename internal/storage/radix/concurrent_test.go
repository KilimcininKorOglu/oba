package radix

import (
	"sync"
	"testing"

	"github.com/KilimcininKorOglu/oba/internal/storage"
	"github.com/KilimcininKorOglu/oba/internal/testutil"
)

// TestSearchDuringWrites searches in every scope while another client adds and
// deletes the entry. A search finds the entry with its location or does not find
// it. The race detector reports a search that reads the tree without its lock.
func TestSearchDuringWrites(t *testing.T) {
	pm, cleanup := createTestPageManager(t)
	defer cleanup()
	tree := testutil.Must(NewRadixTree(pm))(t)
	const (
		parent = "dc=example,dc=com"
		dn     = "ou=users," + parent
		pageID = storage.PageID(7)
		slotID = uint16(3)
	)
	testutil.NoError(t, tree.Insert(parent, 1, 0))

	var searches sync.WaitGroup
	stop := make(chan struct{})
	for base, scopes := range map[string][]Scope{dn: {ScopeBase, ScopeSubtree}, parent: {ScopeOneLevel}} {
		for _, scope := range scopes {
			searches.Go(func() {
				for {
					select {
					case <-stop:
						return
					default:
					}
					iterator, err := tree.Iterator(base, scope)
					if err != nil {
						t.Errorf("search %s: %v", scope, err)
						return
					}
					for _, entry := range iterator.Collect() {
						if entry.DN != dn || entry.PageID != pageID || entry.SlotID != slotID {
							t.Errorf("search %s found %+v", scope, entry)
						}
					}
				}
			})
		}
	}
	for range 300 {
		testutil.NoError(t, tree.Insert(dn, pageID, slotID))
		testutil.NoError(t, tree.Delete(dn))
	}
	close(stop)
	searches.Wait()
}
