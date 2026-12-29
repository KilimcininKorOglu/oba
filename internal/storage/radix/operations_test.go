package radix

import (
	"os"
	"path/filepath"
	"slices"
	"testing"

	"github.com/KilimcininKorOglu/oba/internal/storage"
	"github.com/KilimcininKorOglu/oba/internal/testutil"
)

// Helper function to create a temporary page manager for testing.
func createTestPageManager(t *testing.T) (*storage.PageManager, func()) {
	t.Helper()

	tmpDir, err := os.MkdirTemp("", "radix_test_*")
	if err != nil {
		t.Fatalf("failed to create temp dir: %v", err)
	}

	dbPath := filepath.Join(tmpDir, "test.db")
	opts := storage.DefaultOptions()
	opts.CreateIfNew = true

	pm, err := storage.OpenPageManager(dbPath, opts)
	if err != nil {
		testutil.Remove(t, tmpDir)
		t.Fatalf("failed to create page manager: %v", err)
	}

	cleanup := func() {
		testutil.Close(t, pm)
		testutil.Remove(t, tmpDir)
	}

	return pm, cleanup
}

func TestSplitKey(t *testing.T) {
	components := testutil.Must(SplitKey("uid=alice,ou=users,dc=example,dc=com"))(t)
	if !slices.Equal(components, []string{"dc=com", "dc=example", "ou=users", "uid=alice"}) {
		t.Errorf("components = %q, want those from the top to alice", components)
	}
	for _, key := range []string{"", " ", "invalid", "=value", "uid=a,,dc=com", "uid=a,"} {
		if components, err := SplitKey(key); err == nil {
			t.Errorf("SplitKey(%q) = %q, want an error", key, components)
		}
	}
}

// =============================================================================
// RadixTree Tests
// =============================================================================

func TestNewRadixTree(t *testing.T) {
	pm, cleanup := createTestPageManager(t)
	defer cleanup()

	tree, err := NewRadixTree(pm)
	if err != nil {
		t.Fatalf("failed to create radix tree: %v", err)
	}

	if tree == nil {
		t.Fatal("expected non-nil tree")
	}

	if tree.Root() == nil {
		t.Error("expected non-nil root")
	}

	if tree.RootPageID() == 0 {
		t.Error("expected non-zero root page ID")
	}

	if tree.EntryCount() != 0 {
		t.Errorf("expected 0 entries, got %d", tree.EntryCount())
	}
}

func TestNewRadixTreeNilPageManager(t *testing.T) {
	_, err := NewRadixTree(nil)
	if err != ErrInvalidPageManager {
		t.Errorf("expected ErrInvalidPageManager, got %v", err)
	}
}

func TestRadixTreeInsert(t *testing.T) {
	pm, cleanup := createTestPageManager(t)
	defer cleanup()

	tree, err := NewRadixTree(pm)
	if err != nil {
		t.Fatalf("failed to create radix tree: %v", err)
	}

	// Insert a DN
	dn := "uid=alice,ou=users,dc=example,dc=com"
	err = tree.Insert(dn, storage.PageID(42), 7)
	if err != nil {
		t.Fatalf("failed to insert: %v", err)
	}

	// Verify entry count
	if tree.EntryCount() != 1 {
		t.Errorf("expected 1 entry, got %d", tree.EntryCount())
	}

	// Lookup the entry
	pageID, slotID, found := tree.Lookup(dn)
	if !found {
		t.Error("expected to find entry")
	}
	if pageID != 42 {
		t.Errorf("expected pageID 42, got %d", pageID)
	}
	if slotID != 7 {
		t.Errorf("expected slotID 7, got %d", slotID)
	}
}

func TestRadixTreeInsertMultiple(t *testing.T) {
	pm, cleanup := createTestPageManager(t)
	defer cleanup()

	tree, err := NewRadixTree(pm)
	if err != nil {
		t.Fatalf("failed to create radix tree: %v", err)
	}

	// Insert multiple DNs
	dns := []string{
		"dc=com",
		"dc=example,dc=com",
		"ou=users,dc=example,dc=com",
		"uid=alice,ou=users,dc=example,dc=com",
		"uid=bob,ou=users,dc=example,dc=com",
		"ou=groups,dc=example,dc=com",
		"cn=admins,ou=groups,dc=example,dc=com",
	}

	for i, dn := range dns {
		err = tree.Insert(dn, storage.PageID(uint64(i+1)), uint16(i))
		if err != nil {
			t.Fatalf("failed to insert %s: %v", dn, err)
		}
	}

	// Verify entry count
	if tree.EntryCount() != uint32(len(dns)) {
		t.Errorf("expected %d entries, got %d", len(dns), tree.EntryCount())
	}

	// Verify all entries can be looked up
	for i, dn := range dns {
		pageID, slotID, found := tree.Lookup(dn)
		if !found {
			t.Errorf("expected to find %s", dn)
			continue
		}
		if pageID != storage.PageID(uint64(i+1)) {
			t.Errorf("expected pageID %d for %s, got %d", i+1, dn, pageID)
		}
		if slotID != uint16(i) {
			t.Errorf("expected slotID %d for %s, got %d", i, dn, slotID)
		}
	}
}

func TestRadixTreeInsertDuplicate(t *testing.T) {
	pm, cleanup := createTestPageManager(t)
	defer cleanup()

	tree, err := NewRadixTree(pm)
	if err != nil {
		t.Fatalf("failed to create radix tree: %v", err)
	}

	dn := "uid=alice,ou=users,dc=example,dc=com"

	// First insert should succeed
	err = tree.Insert(dn, storage.PageID(42), 7)
	if err != nil {
		t.Fatalf("failed to insert: %v", err)
	}

	// Second insert should fail
	err = tree.Insert(dn, storage.PageID(100), 10)
	if err != ErrEntryExists {
		t.Errorf("expected ErrEntryExists, got %v", err)
	}
}

func TestRadixTreeInsertInvalidDN(t *testing.T) {
	pm, cleanup := createTestPageManager(t)
	defer cleanup()

	tree, err := NewRadixTree(pm)
	if err != nil {
		t.Fatalf("failed to create radix tree: %v", err)
	}

	// Empty DN
	err = tree.Insert("", storage.PageID(42), 7)
	if err == nil {
		t.Error("expected error for empty DN")
	}

	// Invalid DN
	err = tree.Insert("invalid", storage.PageID(42), 7)
	if err == nil {
		t.Error("expected error for invalid DN")
	}
}

func TestRadixTreeDelete(t *testing.T) {
	pm, cleanup := createTestPageManager(t)
	defer cleanup()

	tree, err := NewRadixTree(pm)
	if err != nil {
		t.Fatalf("failed to create radix tree: %v", err)
	}

	dn := "uid=alice,ou=users,dc=example,dc=com"

	// Insert
	err = tree.Insert(dn, storage.PageID(42), 7)
	if err != nil {
		t.Fatalf("failed to insert: %v", err)
	}

	// Delete
	err = tree.Delete(dn)
	if err != nil {
		t.Fatalf("failed to delete: %v", err)
	}

	// Verify entry count
	if tree.EntryCount() != 0 {
		t.Errorf("expected 0 entries, got %d", tree.EntryCount())
	}

	// Verify lookup fails
	_, _, found := tree.Lookup(dn)
	if found {
		t.Error("expected entry to be deleted")
	}
}

func TestRadixTreeDeleteNonExistent(t *testing.T) {
	pm, cleanup := createTestPageManager(t)
	defer cleanup()

	tree, err := NewRadixTree(pm)
	if err != nil {
		t.Fatalf("failed to create radix tree: %v", err)
	}

	err = tree.Delete("uid=nonexistent,dc=example,dc=com")
	if err != ErrEntryNotFound {
		t.Errorf("expected ErrEntryNotFound, got %v", err)
	}
}

func TestRadixTreeDeleteWithChildren(t *testing.T) {
	pm, cleanup := createTestPageManager(t)
	defer cleanup()

	tree, err := NewRadixTree(pm)
	if err != nil {
		t.Fatalf("failed to create radix tree: %v", err)
	}

	// Insert parent and child
	parentDN := "ou=users,dc=example,dc=com"
	childDN := "uid=alice,ou=users,dc=example,dc=com"

	err = tree.Insert(parentDN, storage.PageID(1), 1)
	if err != nil {
		t.Fatalf("failed to insert parent: %v", err)
	}

	err = tree.Insert(childDN, storage.PageID(2), 2)
	if err != nil {
		t.Fatalf("failed to insert child: %v", err)
	}

	// Delete parent (should succeed, child remains)
	err = tree.Delete(parentDN)
	if err != nil {
		t.Fatalf("failed to delete parent: %v", err)
	}

	// Parent should be gone
	_, _, found := tree.Lookup(parentDN)
	if found {
		t.Error("expected parent to be deleted")
	}

	// Child should still exist
	_, _, found = tree.Lookup(childDN)
	if !found {
		t.Error("expected child to still exist")
	}

	// Entry count should be 1
	if tree.EntryCount() != 1 {
		t.Errorf("expected 1 entry, got %d", tree.EntryCount())
	}
}

func TestRadixTreeDeleteCleansUpEmptyNodes(t *testing.T) {
	pm, cleanup := createTestPageManager(t)
	defer cleanup()

	tree, err := NewRadixTree(pm)
	if err != nil {
		t.Fatalf("failed to create radix tree: %v", err)
	}

	// Insert a deep entry
	dn := "uid=alice,ou=users,dc=example,dc=com"
	err = tree.Insert(dn, storage.PageID(42), 7)
	if err != nil {
		t.Fatalf("failed to insert: %v", err)
	}

	// Delete it
	err = tree.Delete(dn)
	if err != nil {
		t.Fatalf("failed to delete: %v", err)
	}

	// The tree should be empty (intermediate nodes cleaned up)
	stats := tree.Stats()
	if stats.EntryNodes != 0 {
		t.Errorf("expected 0 entry nodes, got %d", stats.EntryNodes)
	}
}

func TestRadixTreeLookup(t *testing.T) {
	pm, cleanup := createTestPageManager(t)
	defer cleanup()

	tree, err := NewRadixTree(pm)
	if err != nil {
		t.Fatalf("failed to create radix tree: %v", err)
	}

	dn := "uid=alice,ou=users,dc=example,dc=com"
	err = tree.Insert(dn, storage.PageID(42), 7)
	if err != nil {
		t.Fatalf("failed to insert: %v", err)
	}

	// Lookup existing
	pageID, slotID, found := tree.Lookup(dn)
	if !found {
		t.Error("expected to find entry")
	}
	if pageID != 42 || slotID != 7 {
		t.Errorf("expected (42, 7), got (%d, %d)", pageID, slotID)
	}

	// Lookup non-existing
	_, _, found = tree.Lookup("uid=bob,ou=users,dc=example,dc=com")
	if found {
		t.Error("expected not to find entry")
	}

	// Lookup intermediate node (no entry)
	_, _, found = tree.Lookup("ou=users,dc=example,dc=com")
	if found {
		t.Error("expected not to find intermediate node")
	}
}

func TestRadixTreeExists(t *testing.T) {
	pm, cleanup := createTestPageManager(t)
	defer cleanup()

	tree, err := NewRadixTree(pm)
	if err != nil {
		t.Fatalf("failed to create radix tree: %v", err)
	}

	dn := "uid=alice,ou=users,dc=example,dc=com"
	err = tree.Insert(dn, storage.PageID(42), 7)
	if err != nil {
		t.Fatalf("failed to insert: %v", err)
	}

	if !tree.Exists(dn) {
		t.Error("expected entry to exist")
	}

	if tree.Exists("uid=bob,ou=users,dc=example,dc=com") {
		t.Error("expected entry not to exist")
	}
}

func TestRadixTreeUpdate(t *testing.T) {
	pm, cleanup := createTestPageManager(t)
	defer cleanup()

	tree, err := NewRadixTree(pm)
	if err != nil {
		t.Fatalf("failed to create radix tree: %v", err)
	}

	dn := "uid=alice,ou=users,dc=example,dc=com"
	err = tree.Insert(dn, storage.PageID(42), 7)
	if err != nil {
		t.Fatalf("failed to insert: %v", err)
	}

	// Update
	err = tree.Update(dn, storage.PageID(100), 10)
	if err != nil {
		t.Fatalf("failed to update: %v", err)
	}

	// Verify
	pageID, slotID, found := tree.Lookup(dn)
	if !found {
		t.Error("expected to find entry")
	}
	if pageID != 100 || slotID != 10 {
		t.Errorf("expected (100, 10), got (%d, %d)", pageID, slotID)
	}
}

func TestRadixTreeUpdateNonExistent(t *testing.T) {
	pm, cleanup := createTestPageManager(t)
	defer cleanup()

	tree, err := NewRadixTree(pm)
	if err != nil {
		t.Fatalf("failed to create radix tree: %v", err)
	}

	err = tree.Update("uid=nonexistent,dc=example,dc=com", storage.PageID(100), 10)
	if err != ErrEntryNotFound {
		t.Errorf("expected ErrEntryNotFound, got %v", err)
	}
}

func TestRadixTreeGetSubtreeCount(t *testing.T) {
	pm, cleanup := createTestPageManager(t)
	defer cleanup()

	tree, err := NewRadixTree(pm)
	if err != nil {
		t.Fatalf("failed to create radix tree: %v", err)
	}

	// Insert entries
	dns := []string{
		"dc=example,dc=com",
		"ou=users,dc=example,dc=com",
		"uid=alice,ou=users,dc=example,dc=com",
		"uid=bob,ou=users,dc=example,dc=com",
		"ou=groups,dc=example,dc=com",
	}

	for i, dn := range dns {
		err = tree.Insert(dn, storage.PageID(uint64(i+1)), uint16(i))
		if err != nil {
			t.Fatalf("failed to insert %s: %v", dn, err)
		}
	}

	// Check subtree count for ou=users
	count, err := tree.GetSubtreeCount("ou=users,dc=example,dc=com")
	if err != nil {
		t.Fatalf("failed to get subtree count: %v", err)
	}
	// ou=users has itself + alice + bob = 3
	if count != 3 {
		t.Errorf("expected subtree count 3, got %d", count)
	}

	// Check subtree count for dc=example,dc=com
	count, err = tree.GetSubtreeCount("dc=example,dc=com")
	if err != nil {
		t.Fatalf("failed to get subtree count: %v", err)
	}
	// dc=example has all 5 entries
	if count != 5 {
		t.Errorf("expected subtree count 5, got %d", count)
	}
}

func TestRadixTreeHasChildren(t *testing.T) {
	pm, cleanup := createTestPageManager(t)
	defer cleanup()

	tree, err := NewRadixTree(pm)
	if err != nil {
		t.Fatalf("failed to create radix tree: %v", err)
	}

	// Insert parent and child
	parentDN := "ou=users,dc=example,dc=com"
	childDN := "uid=alice,ou=users,dc=example,dc=com"

	err = tree.Insert(parentDN, storage.PageID(1), 1)
	if err != nil {
		t.Fatalf("failed to insert parent: %v", err)
	}

	err = tree.Insert(childDN, storage.PageID(2), 2)
	if err != nil {
		t.Fatalf("failed to insert child: %v", err)
	}

	// Parent should have children
	hasChildren, err := tree.HasChildren(parentDN)
	if err != nil {
		t.Fatalf("failed to check children: %v", err)
	}
	if !hasChildren {
		t.Error("expected parent to have children")
	}

	// Child should not have children
	hasChildren, err = tree.HasChildren(childDN)
	if err != nil {
		t.Fatalf("failed to check children: %v", err)
	}
	if hasChildren {
		t.Error("expected child not to have children")
	}
}

func TestRadixTreeGetParent(t *testing.T) {
	pm, cleanup := createTestPageManager(t)
	defer cleanup()

	tree, err := NewRadixTree(pm)
	if err != nil {
		t.Fatalf("failed to create radix tree: %v", err)
	}

	dn := "uid=alice,ou=users,dc=example,dc=com"
	parentDN, err := tree.GetParent(dn)
	if err != nil {
		t.Fatalf("failed to get parent: %v", err)
	}

	expected := "ou=users,dc=example,dc=com"
	if parentDN != expected {
		t.Errorf("expected %q, got %q", expected, parentDN)
	}
}

func TestRadixTreeIterateSubtree(t *testing.T) {
	pm, cleanup := createTestPageManager(t)
	defer cleanup()

	tree, err := NewRadixTree(pm)
	if err != nil {
		t.Fatalf("failed to create radix tree: %v", err)
	}

	// Insert entries
	dns := []string{
		"dc=example,dc=com",
		"ou=users,dc=example,dc=com",
		"uid=alice,ou=users,dc=example,dc=com",
		"uid=bob,ou=users,dc=example,dc=com",
		"ou=groups,dc=example,dc=com",
	}

	for i, dn := range dns {
		err = tree.Insert(dn, storage.PageID(uint64(i+1)), uint16(i))
		if err != nil {
			t.Fatalf("failed to insert %s: %v", dn, err)
		}
	}

	// Iterate all entries
	var visited []string
	err = tree.IterateSubtree("", func(dn string, pageID storage.PageID, slotID uint16) bool {
		visited = append(visited, dn)
		return true
	})
	if err != nil {
		t.Fatalf("failed to iterate: %v", err)
	}

	if len(visited) != len(dns) {
		t.Errorf("expected %d entries, visited %d", len(dns), len(visited))
	}

	// Iterate subtree of ou=users
	visited = nil
	err = tree.IterateSubtree("ou=users,dc=example,dc=com", func(dn string, pageID storage.PageID, slotID uint16) bool {
		visited = append(visited, dn)
		return true
	})
	if err != nil {
		t.Fatalf("failed to iterate subtree: %v", err)
	}

	// Should include ou=users, alice, bob
	if len(visited) != 3 {
		t.Errorf("expected 3 entries in subtree, visited %d", len(visited))
	}
}

func TestRadixTreeIterateOneLevelChildren(t *testing.T) {
	pm, cleanup := createTestPageManager(t)
	defer cleanup()

	tree, err := NewRadixTree(pm)
	if err != nil {
		t.Fatalf("failed to create radix tree: %v", err)
	}

	// Insert entries
	dns := []string{
		"dc=example,dc=com",
		"ou=users,dc=example,dc=com",
		"uid=alice,ou=users,dc=example,dc=com",
		"uid=bob,ou=users,dc=example,dc=com",
		"ou=groups,dc=example,dc=com",
	}

	for i, dn := range dns {
		err = tree.Insert(dn, storage.PageID(uint64(i+1)), uint16(i))
		if err != nil {
			t.Fatalf("failed to insert %s: %v", dn, err)
		}
	}

	// Iterate one level children of dc=example,dc=com
	var visited []string
	err = tree.IterateOneLevelChildren("dc=example,dc=com", func(dn string, pageID storage.PageID, slotID uint16) bool {
		visited = append(visited, dn)
		return true
	})
	if err != nil {
		t.Fatalf("failed to iterate: %v", err)
	}

	// Should include ou=users and ou=groups
	if len(visited) != 2 {
		t.Errorf("expected 2 direct children, visited %d", len(visited))
	}
}

func TestRadixTreeClear(t *testing.T) {
	pm, cleanup := createTestPageManager(t)
	defer cleanup()

	tree, err := NewRadixTree(pm)
	if err != nil {
		t.Fatalf("failed to create radix tree: %v", err)
	}

	// Insert some entries
	err = tree.Insert("uid=alice,ou=users,dc=example,dc=com", storage.PageID(1), 1)
	if err != nil {
		t.Fatalf("failed to insert: %v", err)
	}

	err = tree.Insert("uid=bob,ou=users,dc=example,dc=com", storage.PageID(2), 2)
	if err != nil {
		t.Fatalf("failed to insert: %v", err)
	}

	// Clear
	err = tree.Clear()
	if err != nil {
		t.Fatalf("failed to clear: %v", err)
	}

	// Verify empty
	if tree.EntryCount() != 0 {
		t.Errorf("expected 0 entries, got %d", tree.EntryCount())
	}
}

func TestRadixTreeStats(t *testing.T) {
	pm, cleanup := createTestPageManager(t)
	defer cleanup()

	tree, err := NewRadixTree(pm)
	if err != nil {
		t.Fatalf("failed to create radix tree: %v", err)
	}

	// Insert entries
	dns := []string{
		"dc=example,dc=com",
		"ou=users,dc=example,dc=com",
		"uid=alice,ou=users,dc=example,dc=com",
	}

	for i, dn := range dns {
		err = tree.Insert(dn, storage.PageID(uint64(i+1)), uint16(i))
		if err != nil {
			t.Fatalf("failed to insert %s: %v", dn, err)
		}
	}

	stats := tree.Stats()

	if stats.TotalEntries != 3 {
		t.Errorf("expected 3 total entries, got %d", stats.TotalEntries)
	}

	if stats.EntryNodes != 3 {
		t.Errorf("expected 3 entry nodes, got %d", stats.EntryNodes)
	}

	// Max depth should be 4 (root -> dc=com -> dc=example -> ou=users -> uid=alice)
	if stats.MaxDepth < 3 {
		t.Errorf("expected max depth >= 3, got %d", stats.MaxDepth)
	}
}

func TestRadixTreePersistence(t *testing.T) {
	tmpDir, err := os.MkdirTemp("", "radix_persist_test_*")
	if err != nil {
		t.Fatalf("failed to create temp dir: %v", err)
	}
	defer testutil.Remove(t, tmpDir)

	dbPath := filepath.Join(tmpDir, "test.db")
	opts := storage.DefaultOptions()
	opts.CreateIfNew = true

	// Create and populate tree
	pm, err := storage.OpenPageManager(dbPath, opts)
	if err != nil {
		t.Fatalf("failed to create page manager: %v", err)
	}

	tree, err := NewRadixTree(pm)
	if err != nil {
		t.Fatalf("failed to create radix tree: %v", err)
	}

	rootPageID := tree.RootPageID()

	dn := "uid=alice,ou=users,dc=example,dc=com"
	err = tree.Insert(dn, storage.PageID(42), 7)
	if err != nil {
		t.Fatalf("failed to insert: %v", err)
	}
	testutil.NoError(t, tree.Persist())

	// Close
	testutil.Close(t, pm)

	// Reopen
	pm2, err := storage.OpenPageManager(dbPath, opts)
	if err != nil {
		t.Fatalf("failed to reopen page manager: %v", err)
	}
	defer testutil.Close(t, pm2)

	tree2, err := NewRadixTreeWithRoot(pm2, rootPageID)
	if err != nil {
		t.Fatalf("failed to load radix tree: %v", err)
	}

	// Verify entry persisted
	pageID, slotID, found := tree2.Lookup(dn)
	if !found {
		t.Error("expected to find entry after reload")
	}
	if pageID != 42 || slotID != 7 {
		t.Errorf("expected (42, 7), got (%d, %d)", pageID, slotID)
	}
}

// The cost of a write must not depend on the number of entries. A page write per
// change needs a walk over the whole tree, so the page stays as it is until
// Persist.
func TestWritesLeavePageUntilPersist(t *testing.T) {
	pm, cleanup := createTestPageManager(t)
	defer cleanup()
	tree := testutil.Must(NewRadixTree(pm))(t)
	stored := func() string {
		return string(testutil.Must(pm.ReadPage(tree.RootPageID()))(t).Data)
	}
	empty := stored()

	const dn = "uid=alice,ou=users,dc=example,dc=com"
	for _, write := range []func() error{
		func() error { return tree.Insert(dn, 42, 7) },
		func() error { return tree.Update(dn, 43, 7) },
		func() error { return tree.Insert("uid=bob,ou=users,dc=example,dc=com", 44, 0) },
		func() error { return tree.Delete(dn) },
	} {
		testutil.NoError(t, write())
		if stored() != empty {
			t.Fatal("a write changed the page of the tree")
		}
	}

	testutil.NoError(t, tree.Persist())
	if stored() == empty {
		t.Error("Persist did not write the tree")
	}
}

func TestRadixTreeSubtreeCountAccuracy(t *testing.T) {
	pm, cleanup := createTestPageManager(t)
	defer cleanup()

	tree, err := NewRadixTree(pm)
	if err != nil {
		t.Fatalf("failed to create radix tree: %v", err)
	}

	// Insert entries in a specific order
	dns := []string{
		"dc=com",
		"dc=example,dc=com",
		"ou=users,dc=example,dc=com",
		"uid=alice,ou=users,dc=example,dc=com",
		"uid=bob,ou=users,dc=example,dc=com",
		"uid=charlie,ou=users,dc=example,dc=com",
		"ou=groups,dc=example,dc=com",
		"cn=admins,ou=groups,dc=example,dc=com",
	}

	for i, dn := range dns {
		err = tree.Insert(dn, storage.PageID(uint64(i+1)), uint16(i))
		if err != nil {
			t.Fatalf("failed to insert %s: %v", dn, err)
		}
	}

	// Verify subtree counts
	tests := []struct {
		dn       string
		expected uint32
	}{
		{"dc=com", 8},
		{"dc=example,dc=com", 7},
		{"ou=users,dc=example,dc=com", 4},
		{"ou=groups,dc=example,dc=com", 2},
		{"uid=alice,ou=users,dc=example,dc=com", 1},
	}

	for _, tt := range tests {
		count, err := tree.GetSubtreeCount(tt.dn)
		if err != nil {
			t.Errorf("failed to get subtree count for %s: %v", tt.dn, err)
			continue
		}
		if count != tt.expected {
			t.Errorf("subtree count for %s: expected %d, got %d", tt.dn, tt.expected, count)
		}
	}

	// Delete some entries and verify counts update
	err = tree.Delete("uid=alice,ou=users,dc=example,dc=com")
	if err != nil {
		t.Fatalf("failed to delete: %v", err)
	}

	count, _ := tree.GetSubtreeCount("ou=users,dc=example,dc=com")
	if count != 3 {
		t.Errorf("after delete, expected subtree count 3, got %d", count)
	}

	count, _ = tree.GetSubtreeCount("dc=com")
	if count != 7 {
		t.Errorf("after delete, expected root subtree count 7, got %d", count)
	}
}
