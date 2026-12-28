// Package backend provides the LDAP backend interface that wraps the storage engine
// and provides LDAP-specific operations including authentication, entry validation,
// and coordination with the storage layer.
package backend

import (
	"errors"
	"strings"

	"github.com/KilimcininKorOglu/oba/internal/storage"
	"github.com/KilimcininKorOglu/oba/internal/storage/radix"
)

// ModifyDN errors.
var (
	// ErrNewSuperiorNotFound is returned when the new superior DN does not exist.
	ErrNewSuperiorNotFound = errors.New("backend: new superior not found")
	// ErrAffectsMultipleDSAs is returned when the operation would affect multiple DSAs.
	ErrAffectsMultipleDSAs = errors.New("backend: operation affects multiple DSAs")
)

// ModifyDNRequest represents a request to rename or move an entry.
type ModifyDNRequest struct {
	// DN is the distinguished name of the entry to rename/move.
	DN string
	// NewRDN is the new relative distinguished name.
	NewRDN string
	// DeleteOldRDN indicates whether to delete the old RDN attribute values.
	DeleteOldRDN bool
	// NewSuperior is the optional new parent DN (for moving entries).
	NewSuperior string
}

// ModifyDN renames or moves an entry in the directory.
// This operation:
// 1. Validates the entry exists
// 2. Constructs the new DN from NewRDN and NewSuperior
// 3. Checks if the new DN already exists
// 4. Checks if the new parent exists (if NewSuperior specified)
// 5. Updates the entry DN in storage
// 6. If DeleteOldRDN is true, removes the old RDN attribute values
// 7. Updates any children entries if moving a subtree
func (b *ObaBackend) ModifyDN(req *ModifyDNRequest) error {
	if req == nil {
		return ErrInvalidEntry
	}

	if req.DN == "" || req.NewRDN == "" {
		return ErrInvalidDN
	}

	oldDN := normalizeDN(req.DN)
	newDN, err := b.calculateNewDN(oldDN, normalizeDN(req.NewRDN), req.NewSuperior)
	if err != nil {
		return err
	}
	defer b.locks.lock(oldDN, newDN)()

	var move *entryMove
	err = b.view(func(txn any) error {
		var err error
		move, err = b.planMove(txn, oldDN, req)
		return err
	})
	if err != nil {
		return err
	}

	// If cluster writer is set, route through Raft consensus (atomic operation)
	if b.clusterWriter != nil {
		// Note: subtree moves not supported in cluster mode yet
		if move.hasChildren {
			return errors.New("subtree moves not supported in cluster mode")
		}
		return wrapStorageError(b.clusterWriter.ModifyDN(oldDN, move.entry))
	}

	return b.update(func(txn any) error { return b.applyMove(txn, move) })
}

// entryMove is a checked ModifyDN request.
type entryMove struct {
	oldDN       string
	entry       *storage.Entry // the entry under its new DN
	hasChildren bool
}

// planMove checks the request against the directory and builds the renamed entry.
func (b *ObaBackend) planMove(txn any, oldDN string, req *ModifyDNRequest) (*entryMove, error) {
	storageEntry, err := b.engine.Get(txn, oldDN)
	if err != nil {
		return nil, ErrEntryNotFound
	}

	newRDN := normalizeDN(req.NewRDN)
	newDN, err := b.calculateNewDN(oldDN, newRDN, req.NewSuperior)
	if err != nil {
		return nil, err
	}
	if err := b.checkMoveTarget(txn, oldDN, newDN); err != nil {
		return nil, err
	}

	if req.NewSuperior != "" {
		if _, err := b.engine.Get(txn, normalizeDN(req.NewSuperior)); err != nil {
			return nil, ErrNewSuperiorNotFound
		}
	}

	hasChildren, err := b.hasChildren(txn, oldDN)
	if err != nil {
		return nil, wrapStorageError(err)
	}

	entry := convertFromStorageEntry(storageEntry)
	if req.DeleteOldRDN {
		if oldRDN, err := radix.GetRDN(oldDN); err == nil {
			b.removeRDNAttribute(entry, oldRDN)
		}
	}
	b.addRDNAttribute(entry, newRDN)
	entry.DN = newDN

	// Enforce OU placement rules for user/group object classes.
	if err := validateEntryPlacement(entry); err != nil {
		return nil, err
	}

	return &entryMove{oldDN: oldDN, entry: convertToStorageEntry(entry), hasChildren: hasChildren}, nil
}

// checkMoveTarget returns ErrEntryExists when another entry holds newDN.
func (b *ObaBackend) checkMoveTarget(txn any, oldDN, newDN string) error {
	if strings.EqualFold(oldDN, newDN) {
		return nil
	}
	return b.checkAbsent(txn, newDN)
}

// applyMove replaces the entry and, for a subtree, the DNs of its descendants.
func (b *ObaBackend) applyMove(txn any, move *entryMove) error {
	// Check again within the write transaction to prevent a TOCTOU race
	if err := b.checkMoveTarget(txn, move.oldDN, move.entry.DN); err != nil {
		return err
	}
	if err := b.engine.Delete(txn, move.oldDN); err != nil {
		return wrapStorageError(err)
	}
	if err := b.engine.Put(txn, move.entry); err != nil {
		return wrapStorageError(err)
	}
	if !move.hasChildren {
		return nil
	}
	return b.updateChildrenDNs(txn, move.oldDN, move.entry.DN)
}

// calculateNewDN calculates the new DN based on the new RDN and optional new superior.
func (b *ObaBackend) calculateNewDN(oldDN, newRDN, newSuperior string) (string, error) {
	var parentDN string

	if newSuperior != "" {
		// Use the new superior as the parent
		parentDN = normalizeDN(newSuperior)
	} else {
		// Get the parent of the old DN
		parent, err := radix.GetParentDN(oldDN)
		if err != nil {
			return "", ErrInvalidDN
		}
		parentDN = parent
	}

	// Construct the new DN
	if parentDN == "" {
		// Entry is at root level
		return newRDN, nil
	}

	return newRDN + "," + parentDN, nil
}

// hasChildren checks if an entry has any children.
func (b *ObaBackend) hasChildren(txn any, dn string) (bool, error) {
	// Search for immediate children using one-level scope
	iter := b.engine.SearchByDN(txn, dn, storage.ScopeOneLevel)
	defer iter.Close()

	// If there's at least one child, return true
	if iter.Next() {
		return true, nil
	}

	return false, iter.Error()
}

// updateChildrenDNs updates the DNs of all children when moving a subtree.
func (b *ObaBackend) updateChildrenDNs(txn any, oldParentDN, newParentDN string) error {
	// Get all descendants using subtree scope
	iter := b.engine.SearchByDN(txn, oldParentDN, storage.ScopeSubtree)
	defer iter.Close()

	var children []*storage.Entry
	for iter.Next() {
		entry := iter.Entry()
		if entry == nil {
			continue
		}
		// Skip the parent entry itself (already handled)
		if strings.EqualFold(entry.DN, oldParentDN) {
			continue
		}
		children = append(children, entry.Clone())
	}

	if err := iter.Error(); err != nil {
		return wrapStorageError(err)
	}

	// Update each child's DN
	for _, child := range children {
		oldChildDN := child.DN

		// Calculate new child DN by replacing the old parent prefix with new parent
		newChildDN := b.replaceParentDN(oldChildDN, oldParentDN, newParentDN)

		// Delete old entry
		if err := b.engine.Delete(txn, oldChildDN); err != nil {
			return wrapStorageError(err)
		}

		// Update DN and put new entry
		child.DN = newChildDN
		if err := b.engine.Put(txn, child); err != nil {
			return wrapStorageError(err)
		}
	}

	return nil
}

// replaceParentDN replaces the parent portion of a child DN with a new parent DN.
func (b *ObaBackend) replaceParentDN(childDN, oldParentDN, newParentDN string) string {
	childLower := strings.ToLower(childDN)
	oldParentLower := strings.ToLower(oldParentDN)

	if !strings.HasSuffix(childLower, oldParentLower) {
		return childDN
	}

	// Get the relative part (everything before the old parent suffix)
	relativePart := childDN[:len(childDN)-len(oldParentDN)]

	// Remove trailing comma if present
	relativePart = strings.TrimSuffix(relativePart, ",")

	if relativePart == "" {
		return newParentDN
	}

	return relativePart + "," + newParentDN
}

// removeRDNAttribute removes the attribute values from the old RDN.
func (b *ObaBackend) removeRDNAttribute(entry *Entry, rdn string) {
	// Parse the RDN to get attribute type and value
	attrType, attrValue := parseRDNComponent(rdn)
	if attrType == "" {
		return
	}

	// Remove the specific value from the attribute
	entry.DeleteAttributeValue(attrType, attrValue)
}

// addRDNAttribute adds the attribute values from the new RDN.
func (b *ObaBackend) addRDNAttribute(entry *Entry, rdn string) {
	// Parse the RDN to get attribute type and value
	attrType, attrValue := parseRDNComponent(rdn)
	if attrType == "" {
		return
	}

	// Check if the value already exists
	existingValues := entry.GetAttribute(attrType)
	for _, v := range existingValues {
		if strings.EqualFold(v, attrValue) {
			return // Value already exists
		}
	}

	// Add the new value
	entry.AddAttributeValue(attrType, attrValue)
}

// parseRDNComponent parses an RDN component into attribute type and value.
// Example: "uid=alice" -> ("uid", "alice")
func parseRDNComponent(rdn string) (string, string) {
	before, after, ok := strings.Cut(rdn, "=")
	if !ok {
		return "", ""
	}

	attrType := strings.TrimSpace(before)
	attrValue := strings.TrimSpace(after)

	return strings.ToLower(attrType), attrValue
}
