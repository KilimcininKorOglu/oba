package index

import (
	"errors"
	"fmt"
	"path/filepath"
	"testing"

	"github.com/KilimcininKorOglu/oba/internal/storage"
)

// Enough entries to split the root of the uid index more than once.
const reopenEntries = 1000

// withIndexes opens the index file, runs fn and closes the file again.
func withIndexes(t *testing.T, path string, fn func(im *IndexManager)) {
	t.Helper()
	opts := storage.DefaultOptions()
	opts.CreateIfNew = true
	pm, err := storage.OpenPageManager(path, opts)
	if err != nil {
		t.Fatalf("open page manager: %v", err)
	}
	im, err := NewIndexManager(pm)
	if err != nil {
		t.Fatal(errors.Join(err, pm.Close()))
	}
	fn(im)
	if err := errors.Join(im.Close(), pm.Close()); err != nil {
		t.Fatalf("close: %v", err)
	}
}

func addUsers(t *testing.T, im *IndexManager) {
	t.Helper()
	for i := range reopenEntries {
		uid := fmt.Sprintf("user%d", i)
		entry := NewEntry("uid=" + uid + ",dc=example,dc=com")
		entry.SetAttribute("uid", [][]byte{[]byte(uid)})
		entry.PageID = storage.PageID(i + 1)
		if err := im.UpdateIndexes(nil, entry); err != nil {
			t.Fatalf("index %s: %v", uid, err)
		}
	}
}

func countUsers(t *testing.T, im *IndexManager) int {
	t.Helper()
	found := 0
	for i := range reopenEntries {
		refs, err := im.Search("uid", fmt.Appendf(nil, "user%d", i))
		if err != nil {
			t.Fatalf("search user%d: %v", i, err)
		}
		found += len(refs)
	}
	return found
}

// A deleted entry must leave every index, also after its leaves merged.
func TestDeletedEntriesLeaveTheIndex(t *testing.T) {
	withIndexes(t, filepath.Join(t.TempDir(), "index.oba"), func(im *IndexManager) {
		addUsers(t, im)
		for i := range reopenEntries {
			uid := fmt.Sprintf("user%d", i)
			entry := NewEntry("uid=" + uid + ",dc=example,dc=com")
			entry.SetAttribute("uid", [][]byte{[]byte(uid)})
			entry.PageID = storage.PageID(i + 1)
			if err := im.UpdateIndexes(entry, nil); err != nil {
				t.Fatalf("remove %s: %v", uid, err)
			}
		}
		if found := countUsers(t, im); found != 0 {
			t.Errorf("the index still has %d deleted entries", found)
		}
	})
}

// The metadata of all indexes is in one page. An index that does not fit there
// is refused, and the existing ones stay usable after a reopen.
func TestCreateIndexRefusesFullMetadata(t *testing.T) {
	path := filepath.Join(t.TempDir(), "index.oba")
	var want int
	withIndexes(t, path, func(im *IndexManager) {
		addUsers(t, im)
		var err error
		for i := 0; err == nil && i < 100; i++ {
			err = im.CreateIndex(fmt.Sprintf("%0*d", MaxAttributeNameLength, i), IndexEquality)
		}
		if !errors.Is(err, ErrMetadataFull) {
			t.Fatalf("CreateIndex = %v, want ErrMetadataFull", err)
		}
		want = im.IndexCount()
	})
	withIndexes(t, path, func(im *IndexManager) {
		if got := im.IndexCount(); got != want {
			t.Errorf("%d indexes after the reopen, want %d", got, want)
		}
		if found := countUsers(t, im); found != reopenEntries {
			t.Errorf("found %d of %d users", found, reopenEntries)
		}
	})
}

// An index that grew past its first root page must be complete after a reopen.
func TestGrownIndexIsCompleteAfterReopen(t *testing.T) {
	path := filepath.Join(t.TempDir(), "index.oba")
	withIndexes(t, path, func(im *IndexManager) { addUsers(t, im) })
	withIndexes(t, path, func(im *IndexManager) {
		if got := countUsers(t, im); got != reopenEntries {
			t.Errorf("found %d of %d entries after the reopen", got, reopenEntries)
		}
	})
}

// A cleared index must be empty and must take new entries, also after a reopen.
func TestClearedIndexWorksAfterReopen(t *testing.T) {
	path := filepath.Join(t.TempDir(), "index.oba")
	withIndexes(t, path, func(im *IndexManager) {
		addUsers(t, im)
		if err := im.ClearAll(); err != nil {
			t.Fatalf("ClearAll: %v", err)
		}
		if got := countUsers(t, im); got != 0 {
			t.Errorf("found %d entries after the clear, want 0", got)
		}
		addUsers(t, im)
	})
	withIndexes(t, path, func(im *IndexManager) {
		if got := countUsers(t, im); got != reopenEntries {
			t.Errorf("found %d of %d entries after the reopen", got, reopenEntries)
		}
	})
}
