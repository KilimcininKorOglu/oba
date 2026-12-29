package backend

import (
	"cmp"
	"slices"

	"github.com/KilimcininKorOglu/oba/internal/ldap"
	"github.com/KilimcininKorOglu/oba/internal/schema"
)

// maxSortKeys is how many keys an order can have. Each one needs memory for every
// entry of the result.
const maxSortKeys = 8

// SortError tells why the server cannot sort a result (RFC 2891, 1.2).
type SortError struct {
	Code      ldap.ResultCode
	Attribute string // The key with the error, as the client wrote it
}

func (e *SortError) Error() string {
	return "backend: cannot sort by " + e.Attribute + ": " + e.Code.String()
}

// Order sorts the result of one search. Do not share it between searches.
type Order struct {
	schema *schema.Schema
	keys   []orderKey
}

type orderKey struct {
	attribute schema.Description
	values    schema.Comparison
	reverse   bool
	covered   map[string]bool // Attribute names seen so far
}

// OrderBy returns the order for the keys, the most important one first. A type
// without an ordering rule needs a rule from the client.
func (b *ObaBackend) OrderBy(keys []ldap.SortKey) (*Order, *SortError) {
	o := &Order{schema: b.attributeTypes()}
	for i, key := range keys {
		if i == maxSortKeys {
			return nil, &SortError{ldap.ResultUnwillingToPerform, key.Attribute}
		}
		next, code := o.key(key)
		if code != ldap.ResultSuccess {
			return nil, &SortError{code, key.Attribute}
		}
		o.keys = append(o.keys, next)
	}
	return o, nil
}

func (o *Order) key(key ldap.SortKey) (orderKey, ldap.ResultCode) {
	attribute, known := o.schema.Describe(key.Attribute)
	if !known {
		return orderKey{}, ldap.ResultNoSuchAttribute
	}
	if slices.ContainsFunc(o.keys, func(k orderKey) bool { return k.attribute.Key() == attribute.Key() }) {
		return orderKey{}, ldap.ResultUnwillingToPerform // RFC 2891, 1.1: each attribute only once.
	}
	values, found := o.schema.Ordering(attribute.Type)
	if key.Rule != "" {
		values, found = o.schema.OrderingBy(attribute.Type, key.Rule)
	}
	if !found {
		return orderKey{}, ldap.ResultInappropriateMatching
	}
	return orderKey{attribute: attribute, values: values, reverse: key.Reverse, covered: make(map[string]bool)}, ldap.ResultSuccess
}

// place is where an entry stands: for each key its least value, or nil without
// one.
type place []*string

func (o *Order) placeOf(entry *Entry) place {
	at := make(place, len(o.keys))
	for i := range o.keys {
		at[i] = o.leastValue(&o.keys[i], entry)
	}
	return at
}

// leastValue returns the comparison form of the least value of a key. RFC 2891,
// 2.2: it decides for an attribute with many values, also in reverse order.
func (o *Order) leastValue(key *orderKey, entry *Entry) *string {
	var least *string
	for name, values := range entry.Attributes {
		if !o.covers(key, name) {
			continue
		}
		for _, value := range values {
			if form, ok := key.values.Value([]byte(value)); ok && (least == nil || form < *least) {
				least = &form
			}
		}
	}
	return least
}

func (o *Order) covers(key *orderKey, name string) bool {
	covered, seen := key.covered[name]
	if !seen {
		description, known := o.schema.Describe(name)
		covered = known && o.schema.Covers(key.attribute, description)
		key.covered[name] = covered
	}
	return covered
}

func (o *Order) compare(a, b place) int {
	for i, key := range o.keys {
		result := compareValues(a[i], b[i])
		if key.reverse {
			result = -result
		}
		if result != 0 {
			return result
		}
	}
	return 0
}

// compareValues compares two forms. RFC 2891, 2.2: a missing value is larger than
// every other.
func compareValues(a, b *string) int {
	switch {
	case a == nil && b == nil:
		return 0
	case a == nil:
		return 1
	case b == nil:
		return -1
	}
	return cmp.Compare(*a, *b)
}

// foundEntry is an entry of a result that is not sorted yet.
type foundEntry struct {
	key   schema.Key
	entry *Entry
	place place
}

func (o *Order) sort(entries []foundEntry) {
	slices.SortStableFunc(entries, func(a, b foundEntry) int { return o.compare(a.place, b.place) })
}
