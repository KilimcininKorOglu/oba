package backend

import (
	"errors"
	"fmt"

	"github.com/KilimcininKorOglu/oba/internal/schema"
	"github.com/KilimcininKorOglu/oba/internal/storage"
	"github.com/KilimcininKorOglu/oba/internal/storage/engine"
)

// ParseDN reads a DN. An empty text names the root of the tree.
func (b *ObaBackend) ParseDN(dn string) (schema.DN, error) {
	name, err := b.attributeTypes().ParseDN(dn)
	if err != nil {
		return schema.DN{}, fmt.Errorf("%w: %w", ErrInvalidDN, err)
	}
	return name, nil
}

// entryName reads the DN of an entry. The root of the tree is none.
func (b *ObaBackend) entryName(dn string) (schema.DN, error) {
	name, err := b.ParseDN(dn)
	if err == nil && name.Depth() == 0 {
		return schema.DN{}, ErrInvalidDN
	}
	return name, err
}

// getEntry returns the entry dn, or ErrEntryNotFound.
func (b *ObaBackend) getEntry(dn string) (*Entry, error) {
	name, err := b.entryName(dn)
	if err != nil {
		return nil, err
	}
	stored, err := b.getStored(name.Key())
	if err != nil {
		return nil, err
	}
	return convertFromStorageEntry(stored), nil
}

// getStored returns the stored entry, or ErrEntryNotFound.
func (b *ObaBackend) getStored(key schema.Key) (*storage.Entry, error) {
	var entry *storage.Entry
	err := b.view(func(txn any) error {
		var err error
		entry, err = b.getStoredIn(txn, key)
		return err
	})
	if err != nil {
		return nil, err
	}
	return entry, nil
}

// getStoredIn is getStored in a transaction of the caller.
func (b *ObaBackend) getStoredIn(txn any, key schema.Key) (*storage.Entry, error) {
	entry, err := b.data.GetKey(txn, key)
	if errors.Is(err, engine.ErrEntryNotFound) {
		return nil, ErrEntryNotFound
	}
	return entry, wrapStorageError(err)
}

// rootKey returns the key of the root account of the configuration, or "" when
// there is none. The schema can learn a type of its name later, so the key is not
// kept.
func (b *ObaBackend) rootKey() schema.Key {
	name, err := b.ParseDN(b.rootDN)
	if err != nil {
		return ""
	}
	return name.Key()
}

func (b *ObaBackend) isRootKey(key schema.Key) bool { return key != "" && key == b.rootKey() }

// isRoot tells if dn is the root account of the configuration.
func (b *ObaBackend) isRoot(dn string) bool {
	name, err := b.ParseDN(dn)
	return err == nil && b.isRootKey(name.Key())
}
