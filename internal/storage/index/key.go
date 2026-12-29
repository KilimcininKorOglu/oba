package index

import (
	"bytes"
	"slices"

	"github.com/KilimcininKorOglu/oba/internal/schema"
)

// The key of a value is its comparison form by the equality rule of the
// attribute, cut to MaxIndexedSize. Values that a filter takes as equal thus have
// the same key. Long values can share a key without being equal, so a search must
// compare the values of the entries.

// key returns the key of a stored value. It is empty for a value that the rule
// cannot compare: no equality filter finds it. The values of an attribute without
// a rule are compared by their bytes.
func (im *IndexManager) key(attr string, value []byte) []byte {
	comparison, found := im.schema.Equality(im.schema.GetAttributeType(attr))
	if !found {
		return cut(value)
	}
	prepared, valid := comparison.Value(value)
	if !valid {
		return nil
	}
	return cut([]byte(prepared))
}

// wantedKey returns the key that a filter looks for: the one of the value, or
// with prefix the start of the keys of all values that start with it. Known is
// false when the index cannot tell. A known key that is empty matches nothing.
func (im *IndexManager) wantedKey(attr string, value []byte, prefix bool) (key []byte, known bool) {
	at := im.schema.GetAttributeType(attr)
	comparison, found := im.schema.Equality(at)
	if !found {
		return cut(value), len(value) > 0
	}
	if prefix {
		return im.wantedPrefix(at, value)
	}
	prepared, valid := comparison.Assertion(value)
	if !valid {
		return nil, true
	}
	// The index does not hold empty forms, and an entry can have one.
	return cut([]byte(prepared)), prepared != ""
}

func (im *IndexManager) wantedPrefix(at *schema.AttributeType, value []byte) (key []byte, known bool) {
	substrings, found := im.schema.Substrings(at)
	if !found {
		return nil, false
	}
	prepared, valid := substrings.Prefix(value)
	return cut([]byte(prepared)), valid && prepared != ""
}

func cut(key []byte) []byte { return key[:min(len(key), MaxIndexedSize)] }

// keys returns the keys that an index holds for the values of an attribute, each
// one once.
func (im *IndexManager) keys(attr string, indexType IndexType, values [][]byte) [][]byte {
	if indexType == IndexPresence {
		if len(values) == 0 {
			return nil
		}
		return [][]byte{PresenceMarker} // One key for the whole entry
	}
	var keys [][]byte
	for _, value := range values {
		key := im.key(attr, value)
		switch {
		case len(key) == 0:
		case indexType == IndexSubstring:
			keys = append(keys, generateSubstrings(key)...)
		default:
			keys = append(keys, key)
		}
	}
	slices.SortFunc(keys, bytes.Compare)
	return slices.CompactFunc(keys, bytes.Equal)
}
