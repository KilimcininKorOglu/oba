// Package btree provides B+ Tree implementation for attribute indexing in ObaDB.
package btree

import (
	"bytes"
	"encoding/binary"
	"errors"
	"math"

	"github.com/KilimcininKorOglu/oba/internal/storage"
)

// Serialization constants.
const (
	// BPlusNodeHeaderSize is the size of the B+ tree node header in bytes.
	// Layout:
	//   - Byte 0:      IsLeaf (uint8, 0 or 1)
	//   - Bytes 1-2:   KeyCount (uint16)
	//   - Bytes 3-10:  NextLeaf (PageID/uint64)
	//   - Bytes 11-18: PrevLeaf (PageID/uint64)
	//   - Bytes 19-20: Reserved (2 bytes for alignment)
	BPlusNodeHeaderSize = 21

	// MaxKeySize is the maximum size of a single key in bytes.
	// Keys larger than this will cause an error during serialization.
	MaxKeySize = 1024

	// KeyLengthSize is the size of the key length prefix (2 bytes for uint16).
	KeyLengthSize = 2

	// EntryRefBaseSize is the base size of an EntryRef in bytes (PageID 8 + SlotID 2 + DN length 2 = 12).
	// The actual size varies based on DN length.
	EntryRefBaseSize = 12

	// EntryRefSize is kept for backward compatibility but represents minimum size.
	// Actual size = EntryRefBaseSize + len(DN)
	EntryRefSize = 12

	// PageIDSize is the size of a PageID in bytes.
	PageIDSize = 8
)

// Serialization errors.
var (
	ErrKeyTooLarge        = errors.New("key exceeds maximum size")
	ErrBufferTooSmall     = errors.New("buffer too small for serialization")
	ErrInvalidNodeData    = errors.New("invalid node data")
	ErrNodeTooLarge       = errors.New("node data exceeds page size")
	ErrCorruptedNode      = errors.New("corrupted node data")
	ErrInvalidKeyCount    = errors.New("invalid key count")
	ErrInvalidChildCount  = errors.New("invalid child count for internal node")
	ErrMismatchedKeyValue = errors.New("mismatched key and value count in leaf node")
)

// SerializedSize calculates the serialized size of a B+ tree node.
// This is useful for checking if the node will fit in a page.
func (n *BPlusNode) SerializedSize() int {
	size := BPlusNodeHeaderSize

	// Add key sizes (length prefix + key data)
	for _, key := range n.Keys {
		size += KeyLengthSize + len(key)
	}

	if n.IsLeaf {
		// Leaf nodes store entry references (PageID + SlotID + DN length + DN)
		for _, ref := range n.Values {
			size += EntryRefBaseSize + len(ref.DN)
		}
	} else {
		// Internal nodes store child page IDs
		size += len(n.Children) * PageIDSize
	}

	return size
}

// FitsInPage returns true if the node can be serialized within a page.
func (n *BPlusNode) FitsInPage() bool {
	// Account for page header
	availableSpace := storage.PageSize - storage.PageHeaderSize
	return n.SerializedSize() <= availableSpace
}

// Serialize writes the B+ tree node to a byte slice.
// Returns the number of bytes written.
func (n *BPlusNode) Serialize(buf []byte) (int, error) {
	requiredSize := n.SerializedSize()
	if len(buf) < requiredSize {
		return 0, ErrBufferTooSmall
	}
	// This also proves that every length and count below fits 16 bits.
	if requiredSize > math.MaxUint16 {
		return 0, ErrNodeTooLarge
	}

	if err := n.validate(); err != nil {
		return 0, err
	}

	// The appends stay inside buf, because its length is checked above.
	out := n.appendHeader(buf[:0])
	for _, key := range n.Keys {
		out = binary.LittleEndian.AppendUint16(out, uint16(len(key))) // #nosec G115 -- requiredSize is checked
		out = append(out, key...)
	}
	if !n.IsLeaf {
		for _, child := range n.Children {
			out = binary.LittleEndian.AppendUint64(out, uint64(child))
		}
		return len(out), nil
	}
	for _, ref := range n.Values {
		out = binary.LittleEndian.AppendUint64(out, uint64(ref.PageID))
		out = binary.LittleEndian.AppendUint16(out, ref.SlotID)
		out = binary.LittleEndian.AppendUint16(out, uint16(len(ref.DN))) // #nosec G115 -- requiredSize is checked
		out = append(out, ref.DN...)
	}
	return len(out), nil
}

// validate checks the key sizes and that keys, values and children match.
func (n *BPlusNode) validate() error {
	for _, key := range n.Keys {
		if len(key) > MaxKeySize {
			return ErrKeyTooLarge
		}
	}
	if n.IsLeaf && len(n.Values) != len(n.Keys) {
		return ErrMismatchedKeyValue
	}
	if !n.IsLeaf && len(n.Keys) > 0 && len(n.Children) != len(n.Keys)+1 {
		return ErrInvalidChildCount
	}
	return nil
}

// appendHeader appends the header in the layout of BPlusNodeHeaderSize.
func (n *BPlusNode) appendHeader(out []byte) []byte {
	leaf := byte(0)
	if n.IsLeaf {
		leaf = 1
	}
	out = append(out, leaf)
	out = binary.LittleEndian.AppendUint16(out, uint16(len(n.Keys))) // #nosec G115 -- Serialize checks the node size
	out = binary.LittleEndian.AppendUint64(out, uint64(n.Next))
	out = binary.LittleEndian.AppendUint64(out, uint64(n.Prev))
	return append(out, 0, 0) // reserved
}

// Deserialize reads a B+ tree node from a byte slice.
// The pageID parameter is used to set the node's PageID field.
func (n *BPlusNode) Deserialize(buf []byte, pageID storage.PageID) error {
	if len(buf) < BPlusNodeHeaderSize {
		return ErrBufferTooSmall
	}
	r := &nodeReader{rest: buf}

	n.PageID = pageID
	n.IsLeaf = r.take(1)[0] == 1
	keyCount := r.uint16()
	n.Next = r.pageID()
	n.Prev = r.pageID()
	r.take(2) // reserved

	limit := BPlusOrder - 1
	if n.IsLeaf {
		limit = BPlusLeafCapacity
	}
	if keyCount > limit {
		return ErrInvalidKeyCount
	}

	n.Keys = make([][]byte, keyCount)
	for i := range n.Keys {
		length := r.uint16()
		if length > MaxKeySize {
			return ErrKeyTooLarge
		}
		n.Keys[i] = bytes.Clone(r.take(length))
	}
	n.readItems(r, keyCount)
	if r.short {
		return ErrCorruptedNode
	}
	return nil
}

// readItems reads the values of a leaf or the children of an internal node.
func (n *BPlusNode) readItems(r *nodeReader, keyCount int) {
	n.Values, n.Children = nil, nil
	if n.IsLeaf {
		n.Values = make([]EntryRef, keyCount)
		for i := range n.Values {
			n.Values[i].PageID = r.pageID()
			n.Values[i].SlotID = binary.LittleEndian.Uint16(r.take(2))
			n.Values[i].DN = string(r.take(r.uint16()))
		}
		return
	}
	if keyCount > 0 {
		n.Children = make([]storage.PageID, keyCount+1)
	}
	for i := range n.Children {
		n.Children[i] = r.pageID()
	}
}

// nodeReader reads the fields of a node in order. When the data ends early it
// returns zeros and sets short.
type nodeReader struct {
	rest  []byte
	short bool
}

func (r *nodeReader) take(n int) []byte {
	if r.short || n > len(r.rest) {
		r.short = true
		return make([]byte, n)
	}
	taken := r.rest[:n]
	r.rest = r.rest[n:]
	return taken
}

func (r *nodeReader) uint16() int {
	return int(binary.LittleEndian.Uint16(r.take(2)))
}

func (r *nodeReader) pageID() storage.PageID {
	return storage.PageID(binary.LittleEndian.Uint64(r.take(PageIDSize)))
}

// SerializeToPage serializes the B+ tree node to a storage page.
// The page type is set to PageTypeAttrIndex.
func (n *BPlusNode) SerializeToPage(page *storage.Page) error {
	if !n.FitsInPage() {
		return ErrNodeTooLarge
	}

	// Clear page data
	for i := range page.Data {
		page.Data[i] = 0
	}

	// Serialize node to page data
	_, err := n.Serialize(page.Data)
	if err != nil {
		return err
	}

	// Update page header
	page.Header.PageType = storage.PageTypeAttrIndex
	page.Header.ItemCount = uint16(len(n.Keys)) // #nosec G115 -- the node fits one page

	if n.IsLeaf {
		page.Header.SetLeaf()
	} else {
		page.Header.Flags &^= storage.PageFlagLeaf
	}

	page.Header.FreeSpace = uint16(storage.PageSize - storage.PageHeaderSize - n.SerializedSize()) // #nosec G115 -- the node fits one page
	page.Header.SetDirty()

	return nil
}

// DeserializeFromPage deserializes a B+ tree node from a storage page.
func (n *BPlusNode) DeserializeFromPage(page *storage.Page) error {
	if page.Header.PageType != storage.PageTypeAttrIndex {
		return ErrInvalidNodeData
	}

	return n.Deserialize(page.Data, page.Header.PageID)
}

// NewNodeFromPage creates a new B+ tree node from a storage page.
func NewNodeFromPage(page *storage.Page) (*BPlusNode, error) {
	node := &BPlusNode{}
	if err := node.DeserializeFromPage(page); err != nil {
		return nil, err
	}
	return node, nil
}

// CreatePage creates a new storage page for this node.
func (n *BPlusNode) CreatePage() (*storage.Page, error) {
	page := storage.NewPage(n.PageID, storage.PageTypeAttrIndex)
	if err := n.SerializeToPage(page); err != nil {
		return nil, err
	}
	return page, nil
}

// CalculateMaxKeysForSize calculates the maximum number of keys that can fit
// in a given buffer size, assuming average key size.
func CalculateMaxKeysForSize(bufSize int, avgKeySize int, isLeaf bool) int {
	availableSpace := bufSize - BPlusNodeHeaderSize

	if isLeaf {
		// Each entry needs: key length (2) + key data + entry ref (10)
		entrySize := KeyLengthSize + avgKeySize + EntryRefSize
		return availableSpace / entrySize
	}

	// Internal node: key length (2) + key data + child pointer (8)
	// Plus one extra child pointer
	entrySize := KeyLengthSize + avgKeySize + PageIDSize
	maxKeys := (availableSpace - PageIDSize) / entrySize
	return maxKeys
}
