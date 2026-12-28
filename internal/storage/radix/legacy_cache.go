package radix

import (
	"bytes"
	"encoding/binary"
	"errors"
	"io"

	"github.com/KilimcininKorOglu/oba/internal/storage"
	"github.com/KilimcininKorOglu/oba/internal/storage/cache"
)

// ErrCacheCorrupt is returned for a cache file that cannot be read.
var ErrCacheCorrupt = errors.New("cache data corrupt")

// cachedNodeSize is the size of a cached node without its key and children.
const cachedNodeSize = 23

// LoadCache loads the tree from the cache file of a version before the WAL
// images. It fails when the file is missing, damaged or older than the database.
func (t *RadixTree) LoadCache(path string, expectedTxID uint64) error {
	data, header, err := cache.ReadFile(path, cache.TypeRadix, expectedTxID)
	if err != nil {
		return err
	}
	root, err := readCachedTree(data, header.EntryCount)
	if err != nil {
		return err
	}

	t.mu.Lock()
	defer t.mu.Unlock()
	t.root = root
	t.clearDirty()
	return nil
}

// readCachedTree decodes the nodes. The first one is the root.
func readCachedTree(data []byte, expectedCount uint64) (*Node, error) {
	r := bytes.NewReader(data)
	var count uint32
	if err := binary.Read(r, binary.LittleEndian, &count); err != nil {
		return nil, ErrCacheCorrupt
	}
	if uint64(count) != expectedCount || int64(count) > int64(r.Len()/cachedNodeSize) {
		return nil, ErrCacheCorrupt
	}
	if count == 0 {
		return NewRootNode(), nil
	}

	nodes := make([]*Node, count)
	children := make([][]int32, count)
	for i := range nodes {
		var err error
		if nodes[i], children[i], err = readCachedNode(r); err != nil {
			return nil, errors.Join(ErrCacheCorrupt, err)
		}
	}
	for i := range nodes {
		if err := linkCachedChildren(nodes, i, children[i]); err != nil {
			return nil, err
		}
	}
	return nodes[0], nil
}

// linkCachedChildren adds the nodes at the given positions to their parent.
func linkCachedChildren(nodes []*Node, parent int, children []int32) error {
	for _, child := range children {
		// A child comes after its parent, so the nodes cannot form a loop.
		if int(child) <= parent || int(child) >= len(nodes) || nodes[child].Key == "" {
			return ErrCacheCorrupt
		}
		nodes[parent].addCachedChild(nodes[child])
	}
	return nil
}

func (n *Node) addCachedChild(child *Node) {
	child.Parent = n
	n.Children[child.Key[0]] = child
	n.ChildrenByKey[child.Key] = child
}

// readCachedNode reads a node and the positions of its children.
func readCachedNode(r *bytes.Reader) (*Node, []int32, error) {
	var keyLen uint16
	if err := binary.Read(r, binary.LittleEndian, &keyLen); err != nil {
		return nil, nil, err
	}
	key := make([]byte, keyLen)
	if _, err := io.ReadFull(r, key); err != nil {
		return nil, nil, err
	}
	var fields struct {
		Flags        uint8
		PageID       storage.PageID
		SlotID       uint16
		SubtreeCount uint32
		Parent       int32
		ChildCount   uint16
	}
	if err := binary.Read(r, binary.LittleEndian, &fields); err != nil {
		return nil, nil, err
	}
	children := make([]int32, fields.ChildCount)
	if err := binary.Read(r, binary.LittleEndian, children); err != nil {
		return nil, nil, err
	}

	node := NewNode(string(key))
	node.HasEntry = fields.Flags&0x01 != 0
	node.PageID = fields.PageID
	node.SlotID = fields.SlotID
	node.SubtreeCount = fields.SubtreeCount
	return node, children, nil
}
