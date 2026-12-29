package backend

import (
	"context"
	"errors"

	"github.com/KilimcininKorOglu/oba/internal/replica"
	"github.com/KilimcininKorOglu/oba/internal/schema"
	"github.com/KilimcininKorOglu/oba/internal/storage"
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

// moveTree moves an entry with everything below it for the user bindDN. The user
// needs the rights for each entry. No other write comes between this check and the
// move.
func (s *Session) moveTree(ctx context.Context, w replica.Writer, req *ModifyDNRequest, bindDN string) error {
	b := s.backend
	if req == nil {
		return ErrInvalidEntry
	}
	from, err := b.entryName(req.DN)
	if err != nil {
		return err
	}
	to, err := b.movedDN(from, req)
	if err != nil {
		return err
	}
	if to.Key() == SubschemaDN {
		return ErrReadOnlyEntry
	}
	// The user must not learn from another error if the entry exists.
	if err := s.permitMove(from, to); err != nil {
		return err
	}

	err = w.WriteTree(ctx, func() (replica.Operation, error) { return s.move(from, to, req.DeleteOldRDN, bindDN) })
	if errors.Is(err, replica.NoParent) && req.NewSuperior != "" {
		return ErrNewSuperiorNotFound
	}
	return backendError(err)
}

// move returns the operation of moveTree.
func (s *Session) move(from, to schema.DN, deleteOld bool, bindDN string) (replica.Operation, error) {
	stored, err := s.backend.getStored(from.Key())
	if err != nil {
		return nil, err
	}
	if err := s.begin(stored); err != nil {
		return nil, err
	}
	var tree []schema.DN
	err = s.backend.checkTree(from, to, func(name, moved schema.DN) error {
		tree = append(tree, name)
		return s.permitMove(name, moved)
	})
	if err != nil {
		return nil, err
	}
	linked, err := s.backend.linksToMoved(tree, from, to)
	if err != nil {
		return nil, err
	}
	entry := convertFromStorageEntry(stored)
	if own, found := linked[from.Key()]; found {
		entry = own.entry // The move stores this entry itself.
		delete(linked, from.Key())
	}
	move, err := s.backend.moved(entry, to, deleteOld, bindDN)
	if err != nil {
		return nil, err
	}
	operation, err := s.withLinks(move, linked, bindDN)
	if err != nil {
		return nil, err
	}
	return s.finish(operation, move.Entry)
}

// linksToMoved returns the entries with links to the tree at from, as they are
// after its move.
func (b *ObaBackend) linksToMoved(tree []schema.DN, from, to schema.DN) (map[schema.Key]linkedEntry, error) {
	if from.Key() == to.Key() {
		return nil, nil // Only the spelling changes.
	}
	placed, err := b.placed(&storage.Entry{DN: to.String()})
	if err != nil {
		return nil, err
	}
	if to, err = b.entryName(placed.DN); err != nil {
		return nil, err
	}
	return b.linksTo(tree, func(link schema.DN) (string, bool) {
		if !link.Key().IsWithin(from.Key()) {
			return "", false
		}
		return link.Lowest(link.Depth() - from.Depth()).Below(to).String(), true
	})
}

// moved returns the move of an entry to its new DN.
func (b *ObaBackend) moved(entry *Entry, to schema.DN, deleteOld bool, bindDN string) (replica.Move, error) {
	oldDN := entry.DN
	if err := b.rename(entry, to, deleteOld); err != nil {
		return replica.Move{}, err
	}
	SetOperationalAttrs(entry, OpModify, bindDN)
	if err := b.checkEntry(entry); err != nil {
		return replica.Move{}, err
	}
	return replica.Move{DN: oldDN, Entry: convertToStorageEntry(entry)}, nil
}

// checkTree checks each entry of the tree at from in its new place.
func (b *ObaBackend) checkTree(from, to schema.DN, allowed func(from, to schema.DN) error) error {
	return b.scan(from, storage.ScopeSubtree, nil, func(stored *storage.Entry) error {
		name, err := b.entryName(stored.DN)
		if err != nil {
			return err
		}
		below := name.Depth() - from.Depth()
		moved := name.Lowest(below).Below(to)
		if err := allowed(name, moved); err != nil || below == 0 {
			return err
		}
		classes, err := b.attributeTypes().Classes(convertFromStorageEntry(stored).GetAttribute(attrObjectClass))
		if err != nil {
			return err
		}
		return checkPlacement(moved.Key(), classes)
	})
}

// MovedDN returns the DN that the entry of the request gets, in the spelling of
// the request.
func (b *ObaBackend) MovedDN(req *ModifyDNRequest) (string, error) {
	from, err := b.entryName(req.DN)
	if err != nil {
		return "", err
	}
	to, err := b.movedDN(from, req)
	return to.String(), err
}

// movedDN returns the DN of the entry after the move.
func (b *ObaBackend) movedDN(from schema.DN, req *ModifyDNRequest) (schema.DN, error) {
	name, err := b.entryName(req.NewRDN)
	if err != nil {
		return schema.DN{}, err
	}
	// The new RDN is one name. More of them would hide another parent.
	if name.Depth() != 1 {
		return schema.DN{}, ErrInvalidDN
	}
	parent := from.Above(1)
	if req.NewSuperior != "" {
		if parent, err = b.ParseDN(req.NewSuperior); err != nil {
			return schema.DN{}, err
		}
	}
	return name.Below(parent), nil
}
