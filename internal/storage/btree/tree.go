// Package btree provides B+ Tree implementation for attribute indexing in ObaDB.
package btree

import (
	"errors"
	"sync"

	"github.com/KilimcininKorOglu/oba/internal/storage"
)

// Tree errors.
var (
	ErrTreeNotInitialized = errors.New("b+ tree not initialized")
	ErrKeyNotFound        = errors.New("key not found")
	ErrKeyExists          = errors.New("key already exists")
	ErrInvalidPageManager = errors.New("invalid page manager")
	ErrEmptyKey           = errors.New("key cannot be empty")
	ErrNodeNotFound       = errors.New("node not found")
	ErrInvalidNode        = errors.New("invalid node")
	ErrTreeEmpty          = errors.New("tree is empty")
)

// BPlusTree represents a B+ Tree for attribute indexing.
// It provides efficient lookup, insertion, and deletion of attribute values.
type BPlusTree struct {
	root        storage.PageID
	pageManager *storage.PageManager
	order       int
	mu          sync.RWMutex
}

// NewBPlusTree creates a new BPlusTree with the given PageManager and order.
// The order determines the maximum number of children per internal node.
// If order is 0, the default BPlusOrder is used.
func NewBPlusTree(pm *storage.PageManager, order int) (*BPlusTree, error) {
	if pm == nil {
		return nil, ErrInvalidPageManager
	}

	if order <= 0 {
		order = BPlusOrder
	}

	tree := &BPlusTree{
		root:        InvalidPageID,
		pageManager: pm,
		order:       order,
	}

	// Allocate a root page (initially a leaf node)
	pageID, err := pm.AllocatePage(storage.PageTypeAttrIndex)
	if err != nil {
		return nil, err
	}

	// Create an empty leaf node as the root
	rootNode := NewLeafNode(pageID)
	if err := tree.writeNode(rootNode); err != nil {
		return nil, err
	}

	tree.root = pageID

	return tree, nil
}

// NewBPlusTreeWithRoot creates a BPlusTree loading from an existing root page.
func NewBPlusTreeWithRoot(pm *storage.PageManager, rootPageID storage.PageID, order int) (*BPlusTree, error) {
	if pm == nil {
		return nil, ErrInvalidPageManager
	}

	if order <= 0 {
		order = BPlusOrder
	}

	tree := &BPlusTree{
		root:        rootPageID,
		pageManager: pm,
		order:       order,
	}

	// Verify the root page exists and is valid
	_, err := tree.readNode(rootPageID)
	if err != nil {
		return nil, err
	}

	return tree, nil
}

// Root returns the root page ID of the tree.
func (t *BPlusTree) Root() storage.PageID {
	t.mu.RLock()
	defer t.mu.RUnlock()
	return t.root
}

// Order returns the order of the tree.
func (t *BPlusTree) Order() int {
	return t.order
}

// IsEmpty returns true if the tree has no keys.
func (t *BPlusTree) IsEmpty() bool {
	t.mu.RLock()
	defer t.mu.RUnlock()

	if t.root == InvalidPageID {
		return true
	}

	node, err := t.readNode(t.root)
	if err != nil {
		return true
	}

	return len(node.Keys) == 0
}

// readNode reads a node from disk.
func (t *BPlusTree) readNode(pageID storage.PageID) (*BPlusNode, error) {
	if pageID == InvalidPageID {
		return nil, ErrNodeNotFound
	}

	page, err := t.pageManager.ReadPage(pageID)
	if err != nil {
		return nil, err
	}

	node, err := NewNodeFromPage(page)
	if err != nil {
		return nil, err
	}

	return node, nil
}

// writeNode writes a node to disk.
func (t *BPlusTree) writeNode(node *BPlusNode) error {
	if node == nil {
		return ErrInvalidNode
	}

	page, err := node.CreatePage()
	if err != nil {
		return err
	}

	return t.pageManager.WritePage(page)
}

// allocateNode allocates a new page and creates a node.
func (t *BPlusTree) allocateNode(isLeaf bool) (*BPlusNode, error) {
	pageID, err := t.pageManager.AllocatePage(storage.PageTypeAttrIndex)
	if err != nil {
		return nil, err
	}

	if isLeaf {
		return NewLeafNode(pageID), nil
	}
	return NewInternalNode(pageID), nil
}

// freeNode frees a node's page.
func (t *BPlusTree) freeNode(pageID storage.PageID) error {
	return t.pageManager.FreePage(pageID)
}

// findLeaf finds the first leaf that can contain the given key. The first key
// that is not smaller is in that leaf or in the next one.
func (t *BPlusTree) findLeaf(key []byte) (*BPlusNode, error) {
	if t.root == InvalidPageID {
		return nil, ErrTreeNotInitialized
	}

	node, err := t.readNode(t.root)
	if err != nil {
		return nil, err
	}

	for !node.IsLeaf {
		// A key that equals a separator can be on both sides of it.
		idx, _ := node.FindKeyIndex(key)
		if idx >= len(node.Children) {
			return nil, ErrInvalidNode
		}

		node, err = t.readNode(node.Children[idx])
		if err != nil {
			return nil, err
		}
	}

	return node, nil
}

// findLastLeaf finds the last leaf that can contain the given key.
func (t *BPlusTree) findLastLeaf(key []byte) (*BPlusNode, error) {
	path, err := t.findLeafWithPath(key)
	if err != nil {
		return nil, err
	}
	return path[len(path)-1], nil
}

// findLeafWithPath finds the last leaf that can contain the given key and
// returns the path from root to leaf.
func (t *BPlusTree) findLeafWithPath(key []byte) ([]*BPlusNode, error) {
	if t.root == InvalidPageID {
		return nil, ErrTreeNotInitialized
	}

	var path []*BPlusNode

	node, err := t.readNode(t.root)
	if err != nil {
		return nil, err
	}
	path = append(path, node)

	for !node.IsLeaf {
		childID := node.GetChildForKey(key)
		if childID == InvalidPageID {
			return nil, ErrNodeNotFound
		}

		node, err = t.readNode(childID)
		if err != nil {
			return nil, err
		}
		path = append(path, node)
	}

	return path, nil
}

// Search finds all entry references for the given key.
// Returns an empty slice if the key is not found.
func (t *BPlusTree) Search(key []byte) ([]EntryRef, error) {
	if len(key) == 0 {
		return nil, ErrEmptyKey
	}

	t.mu.RLock()
	defer t.mu.RUnlock()

	if t.root == InvalidPageID {
		return nil, nil
	}
	leaf, err := t.findLeaf(key)
	if err != nil {
		return nil, err
	}

	// The entries of a key can span several leaves.
	var refs []EntryRef
	idx, _ := leaf.FindKeyIndex(key)
	for {
		for ; idx < len(leaf.Keys); idx++ {
			if compareKeys(leaf.Keys[idx], key) != 0 {
				return refs, nil
			}
			refs = append(refs, leaf.Values[idx])
		}
		if leaf.Next == InvalidPageID {
			return refs, nil
		}
		if leaf, err = t.readNode(leaf.Next); err != nil {
			return nil, err
		}
		idx = 0
	}
}

// SearchRange finds all entry references for keys in the range [startKey, endKey].
// If startKey is nil, starts from the beginning.
// If endKey is nil, goes to the end.
func (t *BPlusTree) SearchRange(startKey, endKey []byte) ([]EntryRef, error) {
	var refs []EntryRef
	err := t.Scan(startKey, func(key []byte, ref EntryRef) bool {
		if endKey != nil && compareKeys(key, endKey) > 0 {
			return false
		}
		refs = append(refs, ref)
		return true
	})
	return refs, err
}

// Scan calls visit for each key that is not below startKey, in key order, until
// visit returns false. No write changes the tree meanwhile, so visit must not
// write to it. A nil startKey starts at the first key.
func (t *BPlusTree) Scan(startKey []byte, visit func(key []byte, ref EntryRef) bool) error {
	t.mu.RLock()
	defer t.mu.RUnlock()

	if t.root == InvalidPageID {
		return nil
	}

	leaf, idx, err := t.rangeStart(startKey)
	if err != nil {
		return err
	}
	for {
		for ; idx < len(leaf.Keys); idx++ {
			if !visit(leaf.Keys[idx], leaf.Values[idx]) {
				return nil
			}
		}
		if leaf.Next == InvalidPageID {
			return nil
		}
		if leaf, err = t.readNode(leaf.Next); err != nil {
			return err
		}
		idx = 0
	}
}

// rangeStart returns the position of the first key that is not below startKey. A
// nil startKey selects the first key of the tree.
func (t *BPlusTree) rangeStart(startKey []byte) (*BPlusNode, int, error) {
	if startKey == nil {
		leaf, err := t.findLeftmostLeaf()
		return leaf, 0, err
	}
	leaf, err := t.findLeaf(startKey)
	if err != nil {
		return nil, 0, err
	}
	idx, _ := leaf.FindKeyIndex(startKey)
	return leaf, idx, nil
}

// findLeftmostLeaf finds the leftmost leaf node in the tree.
func (t *BPlusTree) findLeftmostLeaf() (*BPlusNode, error) {
	if t.root == InvalidPageID {
		return nil, ErrTreeNotInitialized
	}

	node, err := t.readNode(t.root)
	if err != nil {
		return nil, err
	}

	for !node.IsLeaf {
		if len(node.Children) == 0 {
			return nil, ErrInvalidNode
		}
		node, err = t.readNode(node.Children[0])
		if err != nil {
			return nil, err
		}
	}

	return node, nil
}

// TreeStats holds statistics about the B+ tree.
type TreeStats struct {
	Height        int
	InternalNodes int
	LeafNodes     int
	TotalKeys     int
	TotalEntries  int
}

// Stats returns statistics about the tree.
func (t *BPlusTree) Stats() (TreeStats, error) {
	t.mu.RLock()
	defer t.mu.RUnlock()

	stats := TreeStats{}
	if t.root == InvalidPageID {
		return stats, nil
	}

	// Calculate height
	node, err := t.readNode(t.root)
	stats.Height = 1
	for err == nil && !node.IsLeaf {
		if len(node.Children) == 0 {
			return stats, ErrInvalidNode
		}
		stats.Height++
		node, err = t.readNode(node.Children[0])
	}

	// Count nodes and keys by traversing leaves
	for err == nil {
		stats.LeafNodes++
		stats.TotalKeys += len(node.Keys)
		stats.TotalEntries += len(node.Values)
		if node.Next == InvalidPageID {
			break
		}
		node, err = t.readNode(node.Next)
	}
	if err != nil {
		return stats, err
	}

	// Estimate internal nodes (this is approximate)
	if stats.Height > 1 {
		stats.InternalNodes = (stats.LeafNodes + t.order - 2) / (t.order - 1)
	}

	return stats, nil
}
