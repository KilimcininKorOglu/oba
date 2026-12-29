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
	return b.submit(context.Background(), request{Action: moveAction, Own: true, Move: req})
}

// moveTree moves an entry with everything below it for the user bindDN. Allowed
// gets the old and the new DN of each entry, and its error stops the move. No
// other write comes between this check and the move.
func (b *ObaBackend) moveTree(ctx context.Context, w replica.Writer, req *ModifyDNRequest, bindDN string, allowed func(oldDN, newDN string) error) error {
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
	if b.isSubschema(newDN) {
		return ErrReadOnlyEntry
	}
	// The user must not learn from another error if the entry exists.
	if err := allowed(oldDN, newDN); err != nil {
		return err
	}

	err = w.WriteTree(ctx, func() (replica.Operation, error) {
		entry, err := b.getEntry(oldDN)
		if err != nil {
			return nil, err
		}
		if err := b.checkTree(oldDN, newDN, allowed); err != nil {
			return nil, err
		}
		return b.moved(entry, newDN, req, bindDN)
	})
	if errors.Is(err, replica.NoParent) && req.NewSuperior != "" {
		return ErrNewSuperiorNotFound
	}
	return backendError(err)
}

// moved returns the move of an entry to its new DN.
func (b *ObaBackend) moved(entry *Entry, newDN string, req *ModifyDNRequest, bindDN string) (replica.Operation, error) {
	oldDN := entry.DN
	if err := b.rename(entry, newDN, req); err != nil {
		return nil, err
	}
	SetOperationalAttrs(entry, OpModify, bindDN)
	if err := b.checkEntry(entry); err != nil {
		return nil, err
	}
	return replica.Move{DN: oldDN, Entry: convertToStorageEntry(entry)}, nil
}

// checkTree checks each entry of the tree at oldDN in its new place.
func (b *ObaBackend) checkTree(oldDN, newDN string, allowed func(oldDN, newDN string) error) error {
	return b.scan(oldDN, storage.ScopeSubtree, nil, func(stored *storage.Entry) error {
		moved := strings.TrimSuffix(stored.DN, oldDN) + newDN
		if err := allowed(stored.DN, moved); err != nil || stored.DN == oldDN {
			return err
		}
		classes, err := b.attributeTypes().Classes(convertFromStorageEntry(stored).GetAttribute(attrObjectClass))
		if err != nil {
			return err
		}
		return checkPlacement(moved, classes)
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
