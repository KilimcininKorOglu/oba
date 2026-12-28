package btree

import (
	"fmt"
	"path/filepath"
	"testing"

	"github.com/KilimcininKorOglu/oba/internal/storage"
)

// newSiblingTestTree returns a tree with keys k1000, k1001 and so on in at
// least two leaves.
func newSiblingTestTree(t *testing.T) *BPlusTree {
	t.Helper()
	pm, err := storage.OpenPageManager(filepath.Join(t.TempDir(), "test.db"), storage.DefaultOptions())
	if err != nil {
		t.Fatalf("OpenPageManager: %v", err)
	}
	t.Cleanup(func() {
		if err := pm.Close(); err != nil {
			t.Errorf("close page manager: %v", err)
		}
	})
	tree, err := NewBPlusTree(pm, 0)
	if err != nil {
		t.Fatalf("NewBPlusTree: %v", err)
	}
	for i := range BPlusLeafCapacity + 1 {
		insertSiblingTestKey(t, tree, fmt.Sprintf("k%d", 1000+i))
	}
	return tree
}

func insertSiblingTestKey(t *testing.T, tree *BPlusTree, key string) {
	t.Helper()
	if err := tree.Insert([]byte(key), EntryRef{PageID: 1}); err != nil {
		t.Fatalf("Insert(%s): %v", key, err)
	}
}

// firstLeaf returns the leaf that holds the smallest keys.
func firstLeaf(t *testing.T, tree *BPlusTree) *BPlusNode {
	t.Helper()
	leaf, err := tree.findLeaf([]byte("a"))
	if err != nil {
		t.Fatalf("findLeaf: %v", err)
	}
	return leaf
}

// breakPage makes the page unreadable as a tree node.
func breakPage(t *testing.T, tree *BPlusTree, id storage.PageID) {
	t.Helper()
	if err := tree.pageManager.WritePage(storage.NewPage(id, storage.PageTypeData)); err != nil {
		t.Fatalf("WritePage: %v", err)
	}
	if _, err := tree.readNode(id); err == nil {
		t.Fatal("the broken page is still readable as a node")
	}
}

// A split must link the new leaf from both sides. When the next leaf cannot be
// updated, the insert fails and the stored leaf stays as it was.
func TestInsertFailsWhenNextLeafCannotBeLinked(t *testing.T) {
	tree := newSiblingTestTree(t)
	leaf := firstLeaf(t, tree)
	if leaf.Next == InvalidPageID {
		t.Fatal("the tree has one leaf, want at least two")
	}
	breakPage(t, tree, leaf.Next)

	var insertErr error
	keysBefore := len(leaf.Keys)
	for i := 0; insertErr == nil && i < BPlusLeafCapacity; i++ {
		keysBefore = len(firstLeaf(t, tree).Keys)
		insertErr = tree.Insert(fmt.Appendf(nil, "a%d", 1000+i), EntryRef{PageID: 1})
	}
	if insertErr == nil {
		t.Fatal("the split succeeded although the next leaf could not be linked")
	}

	after := firstLeaf(t, tree)
	if after.PageID != leaf.PageID || after.Next != leaf.Next || len(after.Keys) != keysBefore {
		t.Errorf("stored leaf changed: page %d next %d keys %d, want page %d next %d keys %d",
			after.PageID, after.Next, len(after.Keys), leaf.PageID, leaf.Next, keysBefore)
	}
}
