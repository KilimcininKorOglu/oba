package backend

import (
	"context"
	"errors"
	"strings"

	"github.com/KilimcininKorOglu/oba/internal/replica"
	"github.com/KilimcininKorOglu/oba/internal/storage"
	"github.com/KilimcininKorOglu/oba/internal/storage/radix"
)

// ErrNewSuperiorNotFound is returned when the new superior DN does not exist.
var ErrNewSuperiorNotFound = errors.New("backend: new superior not found")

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

// ModifyDN renames or moves an entry with everything below it.
func (b *ObaBackend) ModifyDN(req *ModifyDNRequest) error {
	return b.moveTree(req, func(string, string) error { return nil })
}

// moveTree moves an entry with everything below it. Allowed gets the old and the
// new DN of each entry, and its error stops the move. No other write comes
// between this check and the move.
func (b *ObaBackend) moveTree(req *ModifyDNRequest, allowed func(oldDN, newDN string) error) error {
	if req == nil {
		return ErrInvalidEntry
	}
	oldDN, err := writtenDN(req.DN)
	if err != nil {
		return err
	}
	newDN, err := movedDN(oldDN, req)
	if err != nil {
		return err
	}
	// The user must not learn from another error if the entry exists.
	if err := allowed(oldDN, newDN); err != nil {
		return err
	}

	err = b.store.WriteTree(context.Background(), func() (replica.Operation, error) {
		entry, err := b.getEntry(oldDN)
		if err != nil {
			return nil, err
		}
		if err := b.checkTree(oldDN, newDN, allowed); err != nil {
			return nil, err
		}
		b.rename(entry, newDN, req.DeleteOldRDN)
		if err := validateEntryPlacement(entry); err != nil {
			return nil, err
		}
		return replica.Move{DN: oldDN, Entry: convertToStorageEntry(entry)}, nil
	})
	if errors.Is(err, replica.NoParent) && req.NewSuperior != "" {
		return ErrNewSuperiorNotFound
	}
	return backendError(err)
}

// checkTree checks each entry of the tree at oldDN in its new place.
func (b *ObaBackend) checkTree(oldDN, newDN string, allowed func(oldDN, newDN string) error) error {
	return b.scan(oldDN, storage.ScopeSubtree, func(stored *storage.Entry) error {
		moved := strings.TrimSuffix(stored.DN, oldDN) + newDN
		if err := allowed(stored.DN, moved); err != nil || stored.DN == oldDN {
			return err
		}
		entry := convertFromStorageEntry(stored)
		entry.DN = moved
		return validateEntryPlacement(entry)
	})
}

// movedDN returns the DN of the entry after the move.
func movedDN(oldDN string, req *ModifyDNRequest) (string, error) {
	// The new RDN is one part. More of them would hide another parent.
	if parts, err := radix.ParseDN(req.NewRDN); err != nil || len(parts) != 1 {
		return "", ErrInvalidDN
	}
	parent := req.NewSuperior
	if parent == "" {
		var err error
		if parent, err = radix.GetParentDN(oldDN); err != nil {
			return "", ErrInvalidDN
		}
	}
	if parent == "" {
		return writtenDN(req.NewRDN)
	}
	return writtenDN(req.NewRDN + "," + parent)
}

// rename gives the entry its new DN and the attribute value that the DN names.
func (b *ObaBackend) rename(entry *Entry, newDN string, deleteOldRDN bool) {
	if oldRDN, err := radix.GetRDN(entry.DN); err == nil && deleteOldRDN {
		b.removeRDNAttribute(entry, oldRDN)
	}
	if newRDN, err := radix.GetRDN(newDN); err == nil {
		b.addRDNAttribute(entry, newRDN)
	}
	entry.DN = newDN
	entry.SetAttribute(AttrEntryDN, newDN)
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
