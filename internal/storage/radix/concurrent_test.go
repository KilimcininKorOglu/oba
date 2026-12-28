package radix

import (
	"sync"
	"sync/atomic"
	"testing"

	"github.com/KilimcininKorOglu/oba/internal/testutil"
)

// TestSearchDuringWrites searches in every scope while another client adds and
// deletes the entry. A search finds the entry with its location or does not find
// it. The race detector reports a search that reads the tree without its lock.
func TestSearchDuringWrites(t *testing.T) {
	pm, cleanup := createTestPageManager(t)
	defer cleanup()
	tree := testutil.Must(NewRadixTree(pm))(t)
	const parent = "dc=example,dc=com"
	want := IteratorEntry{DN: "ou=users," + parent, PageID: 7, SlotID: 3}
	testutil.NoError(t, tree.Insert(parent, 1, 0))

	var searches sync.WaitGroup
	var stop atomic.Bool
	for scope, base := range map[Scope]string{ScopeBase: want.DN, ScopeSubtree: want.DN, ScopeOneLevel: parent} {
		searches.Go(func() {
			for !stop.Load() {
				searchFor(t, tree, base, scope, want)
			}
		})
	}
	for range 300 {
		testutil.NoError(t, tree.Insert(want.DN, want.PageID, want.SlotID))
		testutil.NoError(t, tree.Delete(want.DN))
	}
	stop.Store(true)
	searches.Wait()
}

// searchFor reports each entry that the search finds and that is not want.
func searchFor(t *testing.T, tree *RadixTree, base string, scope Scope, want IteratorEntry) {
	iterator, err := tree.Iterator(base, scope)
	if err != nil {
		t.Errorf("search %s: %v", scope, err)
		return
	}
	for _, entry := range iterator.Collect() {
		testutil.Equal(t, "entry of the search "+scope.String(), entry, want)
	}
}
