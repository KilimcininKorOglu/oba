// Package index provides the Index Manager for coordinating multiple B+ Tree indexes
// for different attributes in ObaDB.
package index

import (
	"bytes"
	"encoding/binary"
	"errors"
	"slices"
	"strings"
	"sync"

	"github.com/KilimcininKorOglu/oba/internal/storage"
	"github.com/KilimcininKorOglu/oba/internal/storage/btree"
)

// Index Manager errors.
var (
	ErrIndexExists        = errors.New("index already exists")
	ErrIndexNotFound      = errors.New("index not found")
	ErrInvalidAttribute   = errors.New("invalid attribute name")
	ErrManagerClosed      = errors.New("index manager is closed")
	ErrInvalidPageManager = errors.New("invalid page manager")
	ErrMetadataCorrupted  = errors.New("index metadata corrupted")
	ErrMetadataFull       = errors.New("index metadata page is full")
	ErrMetadataNotFound   = errors.New("no index metadata page found")
)

// Metadata page constants.
const (
	// MetadataPageType is a marker byte for index metadata pages. It names the
	// format, so give it a new value when the keys change: the database then
	// rebuilds the indexes.
	MetadataPageType byte = 0xAB

	// MaxAttributeNameLength is the maximum length of an attribute name.
	MaxAttributeNameLength = 256

	// MetadataEntrySize is the size of each index metadata entry.
	// Layout: 1 byte type marker + 1 byte index type + 8 bytes root page ID + 2 bytes attr len + attr name
	MetadataEntryHeaderSize = 12
)

// MaxIndexedSize is the number of bytes of a value that an index holds. A key
// with the longest DN then takes less than half a page, so a full node can
// always be split.
const MaxIndexedSize = 512

// IndexManager coordinates multiple B+ Tree indexes for different attributes.
// It handles index creation, deletion, and maintenance during entry modifications.
type IndexManager struct {
	// indexes maps attribute names to their Index structures.
	indexes map[string]*Index

	// pageManager is the underlying page manager for storage.
	pageManager *storage.PageManager

	// metadataPageID is the page ID where index metadata is stored.
	metadataPageID storage.PageID

	// mu protects concurrent access to the index manager.
	mu sync.RWMutex

	// closed indicates if the manager has been closed.
	closed bool
}

// OpenIndexManager opens the indexes that the PageManager holds. A file without
// readable indexes gives an error, because empty indexes would hide entries.
func OpenIndexManager(pm *storage.PageManager) (*IndexManager, error) {
	if pm == nil {
		return nil, ErrInvalidPageManager
	}
	im := &IndexManager{indexes: make(map[string]*Index), pageManager: pm}
	if err := im.loadMetadata(); err != nil {
		return nil, err
	}
	return im, nil
}

// NewIndexManager creates a new IndexManager with the given PageManager.
// It initializes default indexes for commonly searched attributes.
func NewIndexManager(pm *storage.PageManager) (*IndexManager, error) {
	if pm == nil {
		return nil, ErrInvalidPageManager
	}

	im := &IndexManager{
		indexes:     make(map[string]*Index),
		pageManager: pm,
	}

	// Try to load existing metadata
	if err := im.loadMetadata(); err != nil {
		// Drop any partially loaded state before rebuilding metadata.
		im.indexes = make(map[string]*Index)

		// No existing metadata, create new
		if err := im.initializeMetadata(); err != nil {
			return nil, err
		}

		// Create default indexes
		if err := im.createDefaultIndexes(); err != nil {
			return nil, err
		}
	}

	return im, nil
}

// initializeMetadata allocates a page for storing index metadata.
func (im *IndexManager) initializeMetadata() error {
	pageID, err := im.pageManager.AllocatePage(storage.PageTypeAttrIndex)
	if err != nil {
		return err
	}

	im.metadataPageID = pageID

	// Write initial empty metadata page
	return im.saveMetadata()
}

// loadMetadata loads index metadata from the first available metadata page.
// It scans pages to find the metadata page.
func (im *IndexManager) loadMetadata() error {
	// Scan for metadata page starting from page 1
	totalPages := im.pageManager.TotalPages()

	for pageID := storage.PageID(1); uint64(pageID) < totalPages; pageID++ {
		page, err := im.pageManager.ReadPage(pageID)
		if err != nil {
			continue
		}

		// Check if this is an index metadata page
		if page.Header.PageType == storage.PageTypeAttrIndex && len(page.Data) > 0 && page.Data[0] == MetadataPageType {
			im.metadataPageID = pageID
			return im.parseMetadataPage(page)
		}
	}

	return ErrMetadataNotFound
}

// parseMetadataPage parses index metadata from a page.
func (im *IndexManager) parseMetadataPage(page *storage.Page) error {
	data := page.Data
	if len(data) < 1 || data[0] != MetadataPageType {
		return ErrMetadataCorrupted
	}

	offset := 1 // Skip type marker

	// Read number of indexes
	if offset+2 > len(data) {
		return ErrMetadataCorrupted
	}
	numIndexes := binary.LittleEndian.Uint16(data[offset:])
	offset += 2

	// Read each index metadata
	for range numIndexes {
		if offset+MetadataEntryHeaderSize > len(data) {
			return ErrMetadataCorrupted
		}

		// Read index type
		indexType := IndexType(data[offset])
		offset++

		// Read root page ID
		rootPageID := storage.PageID(binary.LittleEndian.Uint64(data[offset:]))
		offset += 8

		// Read attribute name length
		attrLen := binary.LittleEndian.Uint16(data[offset:])
		offset += 2

		// Validate attribute length
		if attrLen > MaxAttributeNameLength || offset+int(attrLen) > len(data) {
			return ErrMetadataCorrupted
		}

		// Read attribute name
		attribute := string(data[offset : offset+int(attrLen)])
		offset += int(attrLen)

		// Load the B+ Tree for this index
		tree, err := btree.NewBPlusTreeWithRoot(im.pageManager, rootPageID, 0)
		if err != nil {
			return err
		}

		im.indexes[attribute] = &Index{
			Attribute:  attribute,
			Type:       indexType,
			Tree:       tree,
			RootPageID: rootPageID,
		}
	}

	return nil
}

// metadataFits tells whether the metadata page has space for one more index.
func (im *IndexManager) metadataFits(attr string) bool {
	size := 1 + 2 + MetadataEntryHeaderSize + len(attr)
	for name := range im.indexes {
		size += MetadataEntryHeaderSize + len(name)
	}
	return size <= storage.PageSize-storage.PageHeaderSize
}

// saveMetadata saves index metadata to the metadata page. createIndexInternal
// refuses an index that does not fit the page.
func (im *IndexManager) saveMetadata() error {
	page, err := im.pageManager.ReadPage(im.metadataPageID)
	if err != nil {
		// Create new page if it doesn't exist
		page = storage.NewPage(im.metadataPageID, storage.PageTypeAttrIndex)
	}

	// Clear page data
	for i := range page.Data {
		page.Data[i] = 0
	}

	offset := 0

	// Write type marker
	page.Data[offset] = MetadataPageType
	offset++

	// Write number of indexes
	binary.LittleEndian.PutUint16(page.Data[offset:], uint16(len(im.indexes))) // #nosec G115 -- the metadata fits one page
	offset += 2

	// Write each index metadata
	for attr, idx := range im.indexes {
		// Write index type
		page.Data[offset] = byte(idx.Type) // #nosec G115 -- one of three constants
		offset++

		// Write root page ID
		// The root moves when the tree grows or shrinks by a level.
		idx.RootPageID = idx.Tree.Root()
		binary.LittleEndian.PutUint64(page.Data[offset:], uint64(idx.RootPageID))
		offset += 8

		// Write attribute name length
		attrBytes := []byte(attr)
		binary.LittleEndian.PutUint16(page.Data[offset:], uint16(len(attrBytes))) // #nosec G115 -- at most MaxAttributeNameLength
		offset += 2

		// Write attribute name
		copy(page.Data[offset:], attrBytes)
		offset += len(attrBytes)
	}

	page.Header.ItemCount = uint16(len(im.indexes)) // #nosec G115 -- the metadata fits one page

	return im.pageManager.WritePage(page)
}

// createDefaultIndexes creates indexes for commonly searched attributes.
func (im *IndexManager) createDefaultIndexes() error {
	for _, attr := range DefaultIndexedAttributes() {
		if err := im.createIndexInternal(attr, IndexEquality); err != nil && !errors.Is(err, ErrIndexExists) {
			return err
		}
	}
	return nil
}

// CreateIndex creates a new index for the given attribute.
// Returns ErrIndexExists if an index already exists for this attribute.
func (im *IndexManager) CreateIndex(attr string, indexType IndexType) error {
	im.mu.Lock()
	defer im.mu.Unlock()

	if im.closed {
		return ErrManagerClosed
	}

	return im.createIndexInternal(attr, indexType)
}

// createIndexInternal creates an index without locking (caller must hold lock).
func (im *IndexManager) createIndexInternal(attr string, indexType IndexType) error {
	// Normalize attribute name to lowercase
	attr = strings.ToLower(strings.TrimSpace(attr))

	if attr == "" {
		return ErrInvalidAttribute
	}

	if len(attr) > MaxAttributeNameLength {
		return ErrInvalidAttribute
	}

	// Check if index already exists
	if _, exists := im.indexes[attr]; exists {
		return ErrIndexExists
	}

	if !im.metadataFits(attr) {
		return ErrMetadataFull
	}

	// Create a new B+ Tree for this index
	tree, err := btree.NewBPlusTree(im.pageManager, 0)
	if err != nil {
		return err
	}

	im.indexes[attr] = &Index{
		Attribute:  attr,
		Type:       indexType,
		Tree:       tree,
		RootPageID: tree.Root(),
	}

	// Persist metadata
	return im.saveMetadata()
}

// DropIndex removes an index for the given attribute.
// It cleans up all pages used by the index.
func (im *IndexManager) DropIndex(attr string) error {
	im.mu.Lock()
	defer im.mu.Unlock()

	if im.closed {
		return ErrManagerClosed
	}

	// Normalize attribute name
	attr = strings.ToLower(strings.TrimSpace(attr))

	idx, exists := im.indexes[attr]
	if !exists {
		return ErrIndexNotFound
	}

	// Clean up all pages used by the B+ Tree
	if err := im.cleanupTreePages(idx.Tree); err != nil {
		return err
	}

	// Remove from indexes map
	delete(im.indexes, attr)

	// Persist metadata
	return im.saveMetadata()
}

// cleanupTreePages frees all pages used by a B+ Tree.
func (im *IndexManager) cleanupTreePages(tree *btree.BPlusTree) error {
	if tree == nil || tree.Root() == btree.InvalidPageID {
		return nil
	}

	// Collect all page IDs used by the tree
	pageIDs, err := im.collectTreePages(tree.Root())
	if err != nil {
		return err
	}

	// Free all pages
	for _, pageID := range pageIDs {
		if err := im.pageManager.FreePage(pageID); err != nil {
			// Continue freeing other pages even if one fails
			continue
		}
	}

	return nil
}

// collectTreePages collects all page IDs used by a B+ Tree starting from the given root.
func (im *IndexManager) collectTreePages(rootPageID storage.PageID) ([]storage.PageID, error) {
	var pageIDs []storage.PageID
	visited := map[storage.PageID]bool{btree.InvalidPageID: true}

	pending := []storage.PageID{rootPageID}
	for len(pending) > 0 {
		pageID := pending[len(pending)-1]
		pending = pending[:len(pending)-1]
		if visited[pageID] {
			continue
		}
		visited[pageID] = true
		pageIDs = append(pageIDs, pageID)

		page, err := im.pageManager.ReadPage(pageID)
		if err != nil {
			return nil, err
		}
		node := &btree.BPlusNode{}
		if err := node.DeserializeFromPage(page); err != nil {
			continue // Skip invalid nodes
		}

		// An internal node leads to its children, a leaf to the next leaf
		pending = append(pending, node.Children...)
		if node.IsLeaf {
			pending = append(pending, node.Next)
		}
	}

	return pageIDs, nil
}

// GetIndex returns the index for the given attribute.
// Returns (nil, false) if no index exists for this attribute.
func (im *IndexManager) GetIndex(attr string) (*Index, bool) {
	im.mu.RLock()
	defer im.mu.RUnlock()

	if im.closed {
		return nil, false
	}

	// Normalize attribute name
	attr = strings.ToLower(strings.TrimSpace(attr))

	idx, exists := im.indexes[attr]
	return idx, exists
}

// UpdateIndexes updates all indexes when an entry is modified.
// It removes old values and adds new values atomically.
func (im *IndexManager) UpdateIndexes(oldEntry, newEntry *Entry) error {
	im.mu.Lock()
	defer im.mu.Unlock()

	if im.closed {
		return ErrManagerClosed
	}

	// Handle deletion (oldEntry != nil, newEntry == nil)
	if newEntry == nil && oldEntry != nil {
		return im.removeFromIndexes(oldEntry)
	}

	// Handle insertion (oldEntry == nil, newEntry != nil)
	if oldEntry == nil && newEntry != nil {
		return im.addToIndexes(newEntry)
	}

	// Handle update (both non-nil)
	if oldEntry != nil && newEntry != nil {
		// Remove old values first
		if err := im.removeFromIndexes(oldEntry); err != nil {
			return err
		}
		// Add new values
		return im.addToIndexes(newEntry)
	}

	// Both nil - nothing to do
	return nil
}

// addToIndexes adds an entry's attribute values to all relevant indexes.
func (im *IndexManager) addToIndexes(entry *Entry) error {
	if entry == nil {
		return nil
	}

	ref := entry.EntryRef()

	for attr, idx := range im.indexes {
		for _, key := range indexKeys(idx.Type, entry.GetAttribute(attr)) {
			if err := idx.Tree.Insert(key, ref); err != nil {
				return err
			}
		}
	}

	return nil
}

// removeFromIndexes removes an entry's attribute values from all relevant indexes.
func (im *IndexManager) removeFromIndexes(entry *Entry) error {
	if entry == nil {
		return nil
	}

	ref := entry.EntryRef()

	for attr, idx := range im.indexes {
		for _, key := range indexKeys(idx.Type, entry.GetAttribute(attr)) {
			if err := idx.Tree.Delete(key, ref); err != nil && !errors.Is(err, btree.ErrKeyNotFound) {
				return err
			}
		}
	}

	return nil
}

// Fill adds an entry to one index. A new index starts empty and needs every
// entry that already exists.
func (im *IndexManager) Fill(attr string, entry *Entry) error {
	idx, exists := im.GetIndex(attr)
	if !exists {
		return ErrIndexNotFound
	}
	for _, key := range indexKeys(idx.Type, entry.GetAttribute(attr)) {
		if err := idx.Tree.Insert(key, entry.EntryRef()); err != nil {
			return err
		}
	}
	return nil
}

// indexKeys returns the keys that an index holds for the values of an attribute,
// each one once.
func indexKeys(indexType IndexType, values [][]byte) [][]byte {
	var keys [][]byte
	for _, value := range values {
		if len(value) == 0 {
			continue
		}
		switch indexType {
		case IndexEquality:
			keys = append(keys, Key(value))
		case IndexPresence:
			return [][]byte{PresenceMarker} // One key for the whole entry
		case IndexSubstring:
			keys = append(keys, generateSubstrings(Key(value))...)
		}
	}
	slices.SortFunc(keys, bytes.Compare)
	return slices.CompactFunc(keys, bytes.Equal)
}

// generateSubstrings generates all substrings of a value for substring indexing.
// This is used for substring searches like (cn=*admin*).
func generateSubstrings(value []byte) [][]byte {
	if len(value) == 0 {
		return nil
	}

	var substrings [][]byte
	minLen := 3 // Minimum substring length

	// Generate all substrings of length >= minLen
	for start := range value {
		for end := start + minLen; end <= len(value); end++ {
			substr := make([]byte, end-start)
			copy(substr, value[start:end])
			substrings = append(substrings, substr)
		}
	}

	return substrings
}

// ListIndexes returns a list of all indexed attributes.
func (im *IndexManager) ListIndexes() []string {
	im.mu.RLock()
	defer im.mu.RUnlock()

	attrs := make([]string, 0, len(im.indexes))
	for attr := range im.indexes {
		attrs = append(attrs, attr)
	}
	return attrs
}

// Definitions returns the type of each index by attribute name.
func (im *IndexManager) Definitions() map[string]IndexType {
	im.mu.RLock()
	defer im.mu.RUnlock()

	definitions := make(map[string]IndexType, len(im.indexes))
	for attr, idx := range im.indexes {
		definitions[attr] = idx.Type
	}
	return definitions
}

// IndexCount returns the number of indexes.
func (im *IndexManager) IndexCount() int {
	im.mu.RLock()
	defer im.mu.RUnlock()
	return len(im.indexes)
}

// ClearAll clears all data from all indexes.
// The index structure is preserved, only the data is removed.
func (im *IndexManager) ClearAll() error {
	im.mu.Lock()
	defer im.mu.Unlock()

	if im.closed {
		return ErrManagerClosed
	}

	// Recreate each index with a fresh B+ tree
	for _, idx := range im.indexes {
		newTree, err := btree.NewBPlusTree(im.pageManager, 0)
		if err != nil {
			return err
		}
		idx.Tree = newTree
		idx.RootPageID = newTree.Root()
	}

	return im.saveMetadata()
}

// Close closes the index manager and persists all metadata.
func (im *IndexManager) Close() error {
	im.mu.Lock()
	defer im.mu.Unlock()

	if im.closed {
		return ErrManagerClosed
	}

	im.closed = true

	// Save final metadata
	return im.saveMetadata()
}

// Candidates returns the DNs of all entries that can have the value, or with
// prefix a value that starts with it. The caller must compare the values of the
// entries, see Key. It returns false when no index can tell or when there are
// more than limit candidates. A DN can come more than once.
func (im *IndexManager) Candidates(attr string, value []byte, prefix bool, limit int) ([]string, bool, error) {
	im.mu.RLock()
	defer im.mu.RUnlock()

	if im.closed {
		return nil, false, ErrManagerClosed
	}
	idx, exists := im.indexes[strings.ToLower(strings.TrimSpace(attr))]
	// The index does not hold empty values.
	if !exists || idx.Type != IndexEquality || len(value) == 0 {
		return nil, false, nil
	}

	matches := bytes.Equal
	if prefix {
		matches = bytes.HasPrefix
	}
	wanted := Key(value)
	var dns []string
	complete := true
	err := idx.Tree.Scan(wanted, func(key []byte, ref btree.EntryRef) bool {
		if !matches(key, wanted) {
			return false
		}
		complete = len(dns) < limit
		dns = append(dns, ref.DN)
		return complete
	})
	if err != nil || !complete {
		return nil, false, err
	}
	return dns, true, nil
}

// Search returns the entries with the given attribute value. Entries with
// another value can have the same key, so the caller must compare the values.
func (im *IndexManager) Search(attr string, value []byte) ([]btree.EntryRef, error) {
	im.mu.RLock()
	defer im.mu.RUnlock()

	if im.closed {
		return nil, ErrManagerClosed
	}

	attr = strings.ToLower(strings.TrimSpace(attr))

	idx, exists := im.indexes[attr]
	if !exists {
		return nil, ErrIndexNotFound
	}

	return idx.Tree.Search(Key(value))
}

// SearchPresence searches for entries that have the given attribute.
func (im *IndexManager) SearchPresence(attr string) ([]btree.EntryRef, error) {
	im.mu.RLock()
	defer im.mu.RUnlock()

	if im.closed {
		return nil, ErrManagerClosed
	}

	attr = strings.ToLower(strings.TrimSpace(attr))

	idx, exists := im.indexes[attr]
	if !exists {
		return nil, ErrIndexNotFound
	}

	// For presence searches, we search for the presence marker
	return idx.Tree.Search(PresenceMarker)
}

// SearchRange searches for entries with attribute values in the given range.
func (im *IndexManager) SearchRange(attr string, startValue, endValue []byte) ([]btree.EntryRef, error) {
	im.mu.RLock()
	defer im.mu.RUnlock()

	if im.closed {
		return nil, ErrManagerClosed
	}

	attr = strings.ToLower(strings.TrimSpace(attr))

	idx, exists := im.indexes[attr]
	if !exists {
		return nil, ErrIndexNotFound
	}

	return idx.Tree.SearchRange(Key(startValue), Key(endValue))
}

// Sync persists all index metadata to disk.
func (im *IndexManager) Sync() error {
	im.mu.Lock()
	defer im.mu.Unlock()

	if im.closed {
		return ErrManagerClosed
	}

	return im.saveMetadata()
}
