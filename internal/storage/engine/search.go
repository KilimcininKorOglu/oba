package engine

import (
	"fmt"
	"slices"

	"github.com/KilimcininKorOglu/oba/internal/filter"
	"github.com/KilimcininKorOglu/oba/internal/storage"
	"github.com/KilimcininKorOglu/oba/internal/storage/radix"
)

// A DN below SearchByFilter is the key of an entry (schema.Key).
//
// A search first makes a list of DNs and then reads each entry in its snapshot.
// The list can hold too many DNs but never too few:
//
//   - The indexes and the DN tree hold the newest version of each entry. When the
//     reader sees another version, the DN is in VersionStore.ChangedSince, and the
//     list takes all of those.
//   - The list only narrows the search. The caller compares each entry with the
//     filter, because it also knows which attributes the user may search.

// An index answers only when it has few candidates. For more than a part of all
// entries, a read of the whole scope costs less.
const (
	firstCandidates = 64 // the limit of the first try
	moreCandidates  = 8  // the factor for the next limit
	candidateShare  = 4  // the last limit is all entries divided by this
)

// SearchByDN searches for entries by DN with the given scope.
func (db *ObaDB) SearchByDN(txnIface any, baseDN string, scope storage.Scope) storage.Iterator {
	return db.SearchByFilter(txnIface, baseDN, scope, nil)
}

// SearchByFilter returns every entry in the scope that matches the filter, and
// it can return others. The caller compares the entries with the filter.
func (db *ObaDB) SearchByFilter(txnIface any, baseDN string, scope storage.Scope, f *filter.Filter) storage.Iterator {
	db.mu.RLock()
	defer db.mu.RUnlock()

	if db.closed {
		return &errorIterator{err: ErrDatabaseClosed}
	}
	base, err := db.Schema().ParseDN(baseDN)
	if err != nil {
		return &errorIterator{err: fmt.Errorf("%w: %w", ErrInvalidDN, err)}
	}
	view := db.view(txnIface)
	dns, err := db.searchDNs(view, string(base.Key()), radix.Scope(scope), f)
	if err != nil {
		return &errorIterator{err: err}
	}
	return &entryIterator{view: view, dns: dns}
}

// searchDNs returns the keys of the entries to read, in the order of the DN tree.
func (db *ObaDB) searchDNs(view readView, base string, scope radix.Scope, f *filter.Filter) ([]string, error) {
	var path []string
	if base != "" || scope != radix.ScopeSubtree {
		var err error
		if path, err = radix.SplitKey(base); err != nil {
			return nil, err
		}
	}
	if scope == radix.ScopeBase {
		return []string{base}, nil
	}

	db.changeMu.RLock()
	dns, fromIndex, err := db.fromIndexes(f)
	if err == nil && !fromIndex {
		dns, err = db.fromTree(base, scope)
	}
	changed := db.versionStore.ChangedSince(view.snapshot)
	db.changeMu.RUnlock()

	if err != nil || !fromIndex && len(changed) == 0 {
		return dns, err
	}
	return inScope(append(dns, changed...), path, scope)
}

// fromTree returns the DNs of the scope in the DN tree.
func (db *ObaDB) fromTree(base string, scope radix.Scope) ([]string, error) {
	var dns []string
	if scope == radix.ScopeSubtree {
		err := db.radixTree.IterateSubtree(base, func(dn string, _ storage.PageID, _ uint16) bool {
			dns = append(dns, dn)
			return true
		})
		return dns, err
	}
	entries, err := db.radixTree.Iterator(base, scope)
	if err != nil {
		return nil, err
	}
	for _, entry := range entries.Collect() {
		dns = append(dns, entry.DN)
	}
	return dns, nil
}

// inScope returns the DNs of the scope below the base path, each one once and in
// the order of the DN tree.
func inScope(dns []string, base []string, scope radix.Scope) ([]string, error) {
	type place struct {
		dn   string
		path []string
	}
	places := make([]place, 0, len(dns))
	for _, dn := range dns {
		path, err := radix.SplitKey(dn)
		if err != nil {
			return nil, err
		}
		below := len(path) - len(base)
		if below < 0 || !slices.Equal(path[:len(base)], base) || scope == radix.ScopeOneLevel && below != 1 {
			continue
		}
		places = append(places, place{dn: dn, path: path})
	}
	slices.SortFunc(places, func(a, b place) int { return slices.Compare(a.path, b.path) })

	found := make([]string, 0, len(places))
	for _, p := range places {
		if len(found) == 0 || found[len(found)-1] != p.dn {
			found = append(found, p.dn)
		}
	}
	return found, nil
}

// fromIndexes returns the DNs of all entries whose newest version can match the
// filter. It returns false when the indexes cannot tell or do not help.
func (db *ObaDB) fromIndexes(f *filter.Filter) ([]string, bool, error) {
	if f == nil || db.indexManager == nil {
		return nil, false, nil
	}
	last := max(firstCandidates, int(db.radixTree.EntryCount())/candidateShare)
	// The limit grows for all parts of the filter together, so a part with few
	// candidates answers before one with many is read.
	for limit := firstCandidates; ; limit = min(limit*moreCandidates, last) {
		dns, known, err := db.candidates(f, limit)
		if err != nil || known || limit >= last {
			return dns, known, err
		}
	}
}

// candidates returns the DNs of all entries that can match the filter. It
// returns false when the indexes do not know them or one of them has more than
// limit.
func (db *ObaDB) candidates(f *filter.Filter, limit int) ([]string, bool, error) {
	switch {
	case f == nil:
		return nil, false, nil
	case f.Type == filter.FilterEquality, f.Type == filter.FilterApproxMatch:
		return db.indexManager.Candidates(f.Attribute, f.Value, false, limit)
	case f.Type == filter.FilterSubstring && f.Substring != nil:
		return db.indexManager.Candidates(f.Substring.Attribute, f.Substring.Initial, true, limit)
	case f.Type == filter.FilterAnd:
		return db.candidatesOfAny(f.Children, limit)
	case f.Type == filter.FilterOr:
		return db.candidatesOfAll(f.Children, limit)
	}
	return nil, false, nil
}

// candidatesOfAny returns the candidates of the first filter that has known
// ones. An entry must match each filter, so those of one are enough.
func (db *ObaDB) candidatesOfAny(filters []*filter.Filter, limit int) ([]string, bool, error) {
	for _, f := range filters {
		if dns, known, err := db.candidates(f, limit); err != nil || known {
			return dns, known, err
		}
	}
	return nil, false, nil
}

// candidatesOfAll returns the candidates of all filters together.
func (db *ObaDB) candidatesOfAll(filters []*filter.Filter, limit int) ([]string, bool, error) {
	var all []string
	for _, f := range filters {
		dns, known, err := db.candidates(f, limit)
		if err != nil || !known {
			return nil, false, err
		}
		all = append(all, dns...)
	}
	return all, true, nil
}
