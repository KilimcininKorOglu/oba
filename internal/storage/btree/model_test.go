package btree

import (
	"errors"
	"fmt"
	"maps"
	"math/rand/v2"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/KilimcininKorOglu/oba/internal/storage"
)

// treeModel runs each change on a tree and on a map of what the tree must hold.
type treeModel struct {
	t    *testing.T
	tree *BPlusTree
	want map[string]map[EntryRef]bool
}

func newTreeModel(t *testing.T) *treeModel {
	t.Helper()
	opts := storage.DefaultOptions()
	opts.CreateIfNew = true
	pm, err := storage.OpenPageManager(filepath.Join(t.TempDir(), "index.oba"), opts)
	if err != nil {
		t.Fatalf("OpenPageManager: %v", err)
	}
	t.Cleanup(func() {
		if err := pm.Close(); err != nil {
			t.Errorf("close page manager: %v", err)
		}
	})
	tree, err := NewBPlusTree(pm, 0)
	if err != nil {
		t.Fatalf("NewBPlusTree: %v", err)
	}
	return &treeModel{t: t, tree: tree, want: make(map[string]map[EntryRef]bool)}
}

func (m *treeModel) insert(key string, ref EntryRef) {
	m.t.Helper()
	if err := m.tree.Insert([]byte(key), ref); err != nil {
		m.t.Fatalf("Insert(%.20s, %s): %v", key, ref.DN, err)
	}
	if m.want[key] == nil {
		m.want[key] = make(map[EntryRef]bool)
	}
	m.want[key][ref] = true
}

func (m *treeModel) delete(key string, ref EntryRef) {
	m.t.Helper()
	if err := m.tree.Delete([]byte(key), ref); err != nil {
		m.t.Fatalf("Delete(%.20s, %s): %v", key, ref.DN, err)
	}
	delete(m.want[key], ref)
}

// check compares every key, and the order and size of a full scan.
func (m *treeModel) check() {
	m.t.Helper()
	total := 0
	for key, refs := range m.want {
		total += len(refs)
		got, err := m.tree.Search([]byte(key))
		if err != nil && !errors.Is(err, ErrKeyNotFound) {
			m.t.Fatalf("Search(%.20s): %v", key, err)
		}
		found := make(map[EntryRef]bool)
		for _, ref := range got {
			found[ref] = true
			if !refs[ref] {
				m.t.Fatalf("Search(%.20s) returns the deleted entry %s", key, ref.DN)
			}
		}
		if len(found) != len(refs) || len(got) != len(refs) {
			m.t.Fatalf("Search(%.20s) = %d entries, want %d", key, len(got), len(refs))
		}
	}
	all, err := m.tree.SearchRange(nil, nil)
	if err != nil {
		m.t.Fatalf("SearchRange: %v", err)
	}
	if len(all) != total {
		m.t.Fatalf("a full scan returns %d entries, want %d", len(all), total)
	}
	m.checkRanges(total)
}

// checkRanges compares the range searches around some of the keys.
func (m *treeModel) checkRanges(total int) {
	m.t.Helper()
	below, step := 0, len(m.want)/20+1
	for i, key := range slices.Sorted(maps.Keys(m.want)) {
		here := len(m.want[key])
		if i%step == 0 {
			k := []byte(key)
			m.checkCount("SearchRange", key, here)(m.tree.SearchRange(k, k))
			m.checkCount("SearchGreaterThan", key, total-below-here)(m.tree.SearchGreaterThan(k))
			m.checkCount("SearchGreaterThanOrEqual", key, total-below)(m.tree.SearchGreaterThanOrEqual(k))
			m.checkCount("SearchLessThan", key, below)(m.tree.SearchLessThan(k))
			reversed := 0
			for it := m.tree.RangeReverse(k, k); ; reversed++ {
				if _, _, ok := it.Next(); !ok {
					break
				}
			}
			if reversed != here {
				m.t.Fatalf("RangeReverse(%.20s) = %d entries, want %d", key, reversed, here)
			}
		}
		below += here
	}
}

func (m *treeModel) checkCount(name, key string, want int) func([]EntryRef, error) {
	return func(refs []EntryRef, err error) {
		m.t.Helper()
		if err != nil || len(refs) != want {
			m.t.Fatalf("%s(%.20s) = %d entries, %v, want %d", name, key, len(refs), err, want)
		}
	}
}

type modelPair struct {
	key string
	ref EntryRef
}

// modelPairs returns the index keys of n entries for a key function. Each large
// entry has page 0, so only its DN tells it from the others.
func modelPairs(n int, key func(i int) string) []modelPair {
	pairs := make([]modelPair, n)
	for i := range pairs {
		ref := EntryRef{PageID: storage.PageID(i + 1), DN: fmt.Sprintf("uid=user%d,ou=people,dc=example,dc=com", i)}
		if i%3 == 0 {
			ref.PageID = 0
		}
		pairs[i] = modelPair{key: key(i), ref: ref}
	}
	return pairs
}

// The tree must hold exactly the entries that were inserted and not deleted,
// for unique keys, for keys that all entries share, and for long keys.
func TestTreeMatchesModel(t *testing.T) {
	keys := map[string]func(i int) string{
		"unique": func(i int) string { return fmt.Sprintf("user%d", i) },
		"shared": func(int) string { return "person" },
		"few":    func(i int) string { return fmt.Sprintf("class%d", i%5) },
		"mixed": func(i int) string {
			if i%2 == 0 {
				return "person"
			}
			return fmt.Sprintf("p%d", i)
		},
		"long": func(i int) string { return fmt.Sprintf("%d%s", i%300, strings.Repeat("x", i*37%MaxKeySize-10+10)) },
	}
	for name, key := range keys {
		t.Run(name, func(t *testing.T) {
			rng := rand.New(rand.NewPCG(1, 2))
			m := newTreeModel(t)
			pairs := modelPairs(1200, func(i int) string { return key(i)[:min(len(key(i)), MaxKeySize)] })
			rng.Shuffle(len(pairs), func(i, j int) { pairs[i], pairs[j] = pairs[j], pairs[i] })
			for _, p := range pairs {
				m.insert(p.key, p.ref)
			}
			m.check()

			rng.Shuffle(len(pairs), func(i, j int) { pairs[i], pairs[j] = pairs[j], pairs[i] })
			for i, p := range pairs {
				m.delete(p.key, p.ref)
				if i%200 == 0 {
					m.check()
				}
			}
			m.check()
			for _, p := range slices.Backward(pairs) {
				m.insert(p.key, p.ref)
			}
			m.check()
		})
	}
}
