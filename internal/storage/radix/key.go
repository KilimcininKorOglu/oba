package radix

import (
	"errors"
	"fmt"
	"slices"
	"strings"
)

// ErrInvalidKey is returned for a text that is no key of an entry.
var ErrInvalidKey = errors.New("invalid key of an entry")

// SplitKey splits the key of an entry (schema.Key) into the keys of its names,
// from the top to the entry. A value in a key has no plain comma.
func SplitKey(key string) ([]string, error) {
	components := strings.Split(key, ",")
	for _, component := range components {
		if strings.IndexByte(component, '=') < 1 {
			return nil, fmt.Errorf("%w: %q", ErrInvalidKey, key)
		}
	}
	slices.Reverse(components)
	return components, nil
}

// SplitBase splits the key of a search base. The root of the tree, which is no
// entry, has the empty key and no components.
func SplitBase(key string) ([]string, error) {
	if key == "" {
		return nil, nil
	}
	return SplitKey(key)
}

// joinKey is the reverse of SplitKey.
func joinKey(components []string) string {
	names := slices.Clone(components)
	slices.Reverse(names)
	return strings.Join(names, ",")
}
