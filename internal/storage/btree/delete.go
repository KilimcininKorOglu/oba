// Package btree provides B+ Tree implementation for attribute indexing in ObaDB.
package btree

import (
	"errors"
	"slices"

	"github.com/KilimcininKorOglu/oba/internal/storage"
)

// Delete removes the reference to one entry from a key. It returns
// ErrKeyNotFound when the key does not have the entry.
//
// Keys and DNs have any length, so the use of a node is measured in bytes. A
// node below half a page merges with a sibling when both fit one page. If they
// do not, the node stays as it is: two nodes with more than one page of data
// waste little space.
func (t *BPlusTree) Delete(key []byte, ref EntryRef) error {
	if len(key) == 0 {
		return ErrEmptyKey
	}

	t.mu.Lock()
	defer t.mu.Unlock()

	if t.root == InvalidPageID {
		return ErrTreeNotInitialized
	}
	root, err := t.readNode(t.root)
	if err != nil {
		return err
	}
	path, idx, err := t.findEntry([]*BPlusNode{root}, key, ref)
	if err != nil {
		return err
	}
	path[len(path)-1].RemoveKeyAt(idx)
	return t.storeShrunk(path)
}

// findEntry finds the entry below the last node of path. It returns the path to
// its leaf and its index there. A key with many entries can span many leaves.
func (t *BPlusTree) findEntry(path []*BPlusNode, key []byte, ref EntryRef) ([]*BPlusNode, int, error) {
	node := path[len(path)-1]
	first, _ := node.FindKeyIndex(key)
	if node.IsLeaf {
		for i := first; i < len(node.Keys) && compareKeys(node.Keys[i], key) == 0; i++ {
			if node.Values[i].sameEntry(ref) {
				return path, i, nil
			}
		}
		return nil, 0, ErrKeyNotFound
	}

	for i := first; i < len(node.Children); i++ {
		child, err := t.readNode(node.Children[i])
		if err != nil {
			return nil, 0, err
		}
		found, idx, err := t.findEntry(append(path, child), key, ref)
		if !errors.Is(err, ErrKeyNotFound) {
			return found, idx, err
		}
		if i < len(node.Keys) && compareKeys(node.Keys[i], key) > 0 {
			break
		}
	}
	return nil, 0, ErrKeyNotFound
}

// storeShrunk stores the last node of path after a removal, and merges it with
// a sibling when it became small.
func (t *BPlusTree) storeShrunk(path []*BPlusNode) error {
	node := path[len(path)-1]
	if len(path) == 1 {
		return t.storeRoot(node)
	}
	if !node.IsUnderflow() {
		return t.writeNode(node)
	}
	merged, err := t.mergeWithSibling(path)
	if merged || err != nil {
		return err
	}
	if !node.IsLeaf && len(node.Keys) == 0 {
		return t.borrowChild(path)
	}
	return t.writeNode(node)
}

// storeRoot stores the root. An internal root with one child gives its place to
// that child.
func (t *BPlusTree) storeRoot(root *BPlusNode) error {
	if root.IsLeaf || len(root.Keys) > 0 {
		return t.writeNode(root)
	}
	t.root = root.Children[0]
	return t.freeNode(root.PageID)
}

// mergeWithSibling merges the last node of path with its left or right sibling.
// It returns false and changes nothing when no sibling has space.
func (t *BPlusTree) mergeWithSibling(path []*BPlusNode) (bool, error) {
	node, parent := path[len(path)-1], path[len(path)-2]
	idx := findChildIndex(parent, node.PageID)
	if idx == -1 {
		return false, ErrInvalidNode
	}

	for _, leftIdx := range []int{idx - 1, idx} {
		if leftIdx < 0 || leftIdx+1 >= len(parent.Children) {
			continue
		}
		left, right, err := t.siblings(parent, leftIdx, node)
		if err != nil {
			return false, err
		}
		merged := mergedNode(left, right, parent.Keys[leftIdx])
		if merged.IsFull() || !merged.FitsInPage() {
			continue
		}
		if err := t.storeMerged(merged, right); err != nil {
			return false, err
		}
		parent.Keys = slices.Delete(parent.Keys, leftIdx, leftIdx+1)
		parent.Children = slices.Delete(parent.Children, leftIdx+1, leftIdx+2)
		return true, t.storeShrunk(path[:len(path)-1])
	}
	return false, nil
}

// siblings returns the children leftIdx and leftIdx+1 of parent. One of them is
// node, which can differ from its stored form.
func (t *BPlusTree) siblings(parent *BPlusNode, leftIdx int, node *BPlusNode) (left, right *BPlusNode, err error) {
	if parent.Children[leftIdx] == node.PageID {
		right, err = t.readNode(parent.Children[leftIdx+1])
		return node, right, err
	}
	left, err = t.readNode(parent.Children[leftIdx])
	return left, node, err
}

// mergedNode returns a node in the place of left with the content of both.
func mergedNode(left, right *BPlusNode, separator []byte) *BPlusNode {
	merged := *left
	if left.IsLeaf {
		merged.Keys = slices.Concat(left.Keys, right.Keys)
		merged.Values = slices.Concat(left.Values, right.Values)
		merged.Next = right.Next
		return &merged
	}
	merged.Keys = slices.Concat(left.Keys, [][]byte{separator}, right.Keys)
	merged.Children = slices.Concat(left.Children, right.Children)
	return &merged
}

func (t *BPlusTree) storeMerged(merged, right *BPlusNode) error {
	if merged.IsLeaf {
		if err := t.setPrev(right.Next, merged.PageID); err != nil {
			return err
		}
	}
	if err := t.writeNode(merged); err != nil {
		return err
	}
	return t.freeNode(right.PageID)
}

// borrowChild moves one child from a sibling to the last node of path, which is
// an internal node with one child. The sibling is too large to merge with, so
// it has children to give.
func (t *BPlusTree) borrowChild(path []*BPlusNode) error {
	node, parent := path[len(path)-1], path[len(path)-2]
	idx := findChildIndex(parent, node.PageID)
	leftIdx := max(idx-1, 0)
	if len(parent.Children) < 2 {
		return ErrInvalidNode
	}
	left, right, err := t.siblings(parent, leftIdx, node)
	if err != nil {
		return err
	}

	separator := parent.Keys[leftIdx]
	if node == right {
		last := len(left.Keys) - 1
		node.Keys = [][]byte{separator}
		node.Children = slices.Insert(node.Children, 0, left.Children[last+1])
		parent.Keys[leftIdx] = left.Keys[last]
		left.Keys, left.Children = left.Keys[:last], left.Children[:last+1]
	} else {
		node.Keys = [][]byte{separator}
		node.Children = append(node.Children, right.Children[0])
		parent.Keys[leftIdx] = right.Keys[0]
		right.Keys, right.Children = right.Keys[1:], right.Children[1:]
	}
	if err := errors.Join(t.writeNode(left), t.writeNode(right)); err != nil {
		return err
	}
	// The new separator can be longer than the old one.
	return t.storeGrown(path[:len(path)-1])
}

// findChildIndex returns the index of a child in parent, or -1.
func findChildIndex(parent *BPlusNode, childID storage.PageID) int {
	return slices.Index(parent.Children, childID)
}
