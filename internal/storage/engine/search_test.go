package engine

import (
	"errors"
	"fmt"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/KilimcininKorOglu/oba/internal/filter"
	"github.com/KilimcininKorOglu/oba/internal/schema"
	"github.com/KilimcininKorOglu/oba/internal/storage"
	"github.com/KilimcininKorOglu/oba/internal/storage/index"
	"github.com/KilimcininKorOglu/oba/internal/storage/radix"
	"github.com/KilimcininKorOglu/oba/internal/testutil"
)

const (
	base   = "dc=example,dc=com"
	people = "ou=people," + base
	alice  = "uid=alice," + people
)

func equal(attr, value string) *filter.Filter { return filter.NewEqualityFilter(attr, []byte(value)) }

func startsWith(attr, text string) *filter.Filter {
	return filter.NewSubstringFilter(&filter.SubstringFilter{Attribute: attr, Initial: []byte(text)})
}

// person returns an entry with these values of cn.
func person(dn string, names ...string) *storage.Entry {
	entry := storage.NewEntry(dn)
	entry.SetStringAttribute("objectclass", "top", "person")
	entry.SetStringAttribute("uid", uidOf(dn))
	entry.SetStringAttribute("cn", names...)
	return entry
}

func putPerson(db *ObaDB, tx any, dn string, names ...string) error {
	return db.Put(tx, person(dn, names...))
}

func commit(t *testing.T, db *ObaDB, fn func(tx any) error) {
	t.Helper()
	testutil.NoError(t, storage.Update(db, fn))
}

// longName is longer than an index key.
var longName = strings.Repeat("Uzun", index.MaxIndexedSize)

// openPeople returns a database with a tree of entries and their DNs.
func openPeople(t *testing.T, dir string) (*ObaDB, []string) {
	t.Helper()
	db := openTestDB(t, dir, storage.DefaultEngineOptions())
	names := map[string][]string{
		base:                               {"root"},
		people:                             {"people"},
		alice:                              {"Alice Smith", "ALICE SMITH", "Ali"},
		"uid=turkish," + people:            {"İpek Işık"},
		"uid=plain," + people:              {"ipek ışık"},
		"uid=kelvin," + people:             {"\u212Aemal"},
		"uid=long," + people:               {longName + "a"},
		"uid=longer," + people:             {strings.ToUpper(longName) + "b"},
		"uid=empty," + people:              {""},
		`uid=escaped\,ou=people,` + base:   {"Alice Smith"},
		"uid=alice2,ou=people2," + base:    {"Alice Smith"},
		"uid=deep,uid=alice," + people:     {"alice smith"},
		"uid=binary," + people:             {"\xff\xfeabc"},
		"uid=other,ou=people,dc=other":     {"Alice Smith"},
		"uid=kemal," + people:              {"kemal"},
		"uid=second,ou=people2," + base:    {"Zeki"},
		"uid=third,ou=third,ou=x," + base:  {"Zeki"},
		"uid=fourth,ou=third,ou=x," + base: {"Zeki"},
	}
	var dns []string
	commit(t, db, func(tx any) error {
		for dn, values := range names {
			dns = append(dns, dn)
			if err := putPerson(db, tx, dn, values...); err != nil {
				return err
			}
		}
		// RFC 4512, 2.5.2.1: a search for cn finds the values with an option too.
		tagged := person("uid=tagged,"+people, "Tag")
		tagged.SetStringAttribute("cn;lang-tr", "Alice Smith")
		tagged.SetStringAttribute("cn;x-a", "Zeki", "Alice Smith")
		dns = append(dns, tagged.DN)
		if err := db.Put(tx, tagged); err != nil {
			return err
		}
		// Enough others that an index answers before a read of all entries.
		for i := range 300 {
			dn := fmt.Sprintf("uid=user%d,ou=many,%s", i, base)
			dns = append(dns, dn)
			if err := putPerson(db, tx, dn, fmt.Sprintf("Name %d", i)); err != nil {
				return err
			}
		}
		return nil
	})
	return db, dns
}

var testFilters = map[string]*filter.Filter{
	"none":                nil,
	"equal":               equal("cn", "Alice Smith"),
	"other case":          equal("CN", "aLICE sMITH"),
	"dotted I":            equal("cn", "İpek Işık"),
	"plain i":             equal("cn", "IPEK ıŞıK"),
	"kelvin sign":         equal("cn", "KEMAL"),
	"long":                equal("cn", strings.ToLower(longName)+"A"),
	"empty value":         equal("cn", ""),
	"no such value":       equal("cn", "nobody"),
	"invalid text":        equal("cn", "\xff\xfeABC"),
	"start":               startsWith("cn", "ali"),
	"start with dotted I": startsWith("cn", "İP"),
	"start with i":        startsWith("cn", "ip"),
	"start with kelvin":   startsWith("cn", "\u212A"),
	"long start":          startsWith("cn", longName),
	"empty start":         startsWith("cn", ""),
	"many":                equal("objectclass", "person"),
	"no index":            equal("description", "x"),
	"present":             filter.NewPresentFilter("cn"),
	"and":                 filter.NewAndFilter(equal("objectclass", "person"), equal("uid", "ALICE")),
	"and without index":   filter.NewAndFilter(equal("description", "x"), equal("uid", "alice")),
	"empty and":           filter.NewAndFilter(),
	"or":                  filter.NewOrFilter(equal("uid", "alice"), startsWith("cn", "zek")),
	"or without index":    filter.NewOrFilter(equal("uid", "alice"), filter.NewPresentFilter("cn")),
	"empty or":            filter.NewOrFilter(),
	"not":                 filter.NewNotFilter(equal("cn", "Alice Smith")),
	"at least":            filter.NewGreaterOrEqualFilter("cn", []byte("name 9")),
	"at most":             filter.NewLessOrEqualFilter("cn", []byte("B")),
	"approximate":         filter.NewApproxMatchFilter("cn", []byte("alice   smith")),
}

var evaluator = filter.NewEvaluator(schema.LoadDefaultSchema())

func matches(f *filter.Filter, entry *storage.Entry) bool {
	return f == nil || evaluator.Evaluate(f, &filter.Entry{DN: entry.DN, Attributes: entry.Attributes})
}

func isInScope(t *testing.T, dn, base string, scope storage.Scope) bool {
	t.Helper()
	switch scope {
	case storage.ScopeBase:
		return dn == base
	case storage.ScopeOneLevel:
		return testutil.Must(radix.IsDirectChildOf(dn, base))(t)
	default:
		return base == "" || dn == base || testutil.Must(radix.IsDescendantOf(dn, base))(t)
	}
}

// found returns the DNs of the matching entries that a search returns.
func found(t *testing.T, db *ObaDB, tx any, base string, scope storage.Scope, f *filter.Filter) []string {
	t.Helper()
	iter := db.SearchByFilter(tx, base, scope, f)
	defer iter.Close()
	var dns []string
	for iter.Next() {
		if matches(f, iter.Entry()) {
			dns = append(dns, iter.Entry().DN)
		}
	}
	testutil.NoError(t, iter.Error())
	return dns
}

// checkSearches compares every search with a read of each DN by its name, which
// uses neither the indexes nor the DN tree.
func checkSearches(t *testing.T, db *ObaDB, tx any, dns []string) {
	t.Helper()
	var visible []*storage.Entry
	for _, dn := range dns {
		entry, err := db.Get(tx, dn)
		if errors.Is(err, ErrEntryNotFound) {
			continue
		}
		testutil.NoError(t, err)
		visible = append(visible, entry)
	}
	for name, f := range testFilters {
		for _, base := range []string{base, people, alice, "ou=missing," + base} {
			for _, scope := range []storage.Scope{storage.ScopeBase, storage.ScopeOneLevel, storage.ScopeSubtree} {
				checkSearch(t, db, tx, visible, name, base, scope, f)
			}
		}
		checkSearch(t, db, tx, visible, name, "", storage.ScopeSubtree, f)
	}
}

func checkSearch(t *testing.T, db *ObaDB, tx any, visible []*storage.Entry, name, base string, scope storage.Scope, f *filter.Filter) {
	t.Helper()
	var want []string
	for _, entry := range visible {
		if isInScope(t, entry.DN, base, scope) && matches(f, entry) {
			want = append(want, entry.DN)
		}
	}
	got := found(t, db, tx, base, scope, f)
	if again := found(t, db, tx, base, scope, f); !slices.Equal(got, again) {
		t.Errorf("%s below %q in scope %d: the order changed from %q to %q", name, base, scope, got, again)
	}
	slices.Sort(got)
	slices.Sort(want)
	if !slices.Equal(got, want) {
		t.Errorf("%s below %q in scope %d: found %q, want %q", name, base, scope, got, want)
	}
}

// A search with an index finds exactly the entries that match (RFC 4511, 4.5.1).
func TestIndexesFindEveryMatch(t *testing.T) {
	dir := t.TempDir()
	db, dns := openPeople(t, dir)
	checkSearches(t, db, begin(t, db), dns)
	if got := found(t, db, nil, people, storage.ScopeSubtree, equal("uid", "ALICE")); !slices.Equal(got, []string{alice}) {
		t.Errorf("found %q, want %q", got, alice)
	}

	t.Run("after a crash", func(t *testing.T) {
		db := openTestDB(t, crashCopy(t, dir), storage.DefaultEngineOptions())
		checkSearches(t, db, begin(t, db), dns)
	})
	t.Run("read-only after a crash", func(t *testing.T) {
		db := openTestDB(t, crashCopy(t, dir), storage.DefaultEngineOptions().WithReadOnly(true))
		checkSearches(t, db, nil, dns)
	})
}

// Each reader finds the entries of its snapshot while others change them. An
// open transaction finds its own changes.
func TestSearchesSeeTheirSnapshot(t *testing.T) {
	moved := "uid=moved,ou=people2," + base
	changes := map[string]func(db *ObaDB, tx any) error{
		"change": func(db *ObaDB, tx any) error { return putPerson(db, tx, alice, "Zeki") },
		"delete": func(db *ObaDB, tx any) error { return db.Delete(tx, alice) },
		"add":    func(db *ObaDB, tx any) error { return putPerson(db, tx, moved, "Alice Smith") },
		"move": func(db *ObaDB, tx any) error {
			return errors.Join(db.Delete(tx, alice), putPerson(db, tx, moved, "Alice Smith"))
		},
		"change and back": func(db *ObaDB, tx any) error {
			return errors.Join(putPerson(db, tx, alice, "Zeki"), putPerson(db, tx, alice, "Alice Smith"))
		},
		"delete and add": func(db *ObaDB, tx any) error {
			return errors.Join(db.Delete(tx, alice), putPerson(db, tx, alice, "Ali"))
		},
	}
	for name, change := range changes {
		for _, end := range []string{"commit", "rollback"} {
			t.Run(name+" "+end, func(t *testing.T) {
				db, dns := openPeople(t, t.TempDir())
				dns = append(dns, moved)
				before := begin(t, db)
				writer := testutil.Must(db.Begin())(t)
				testutil.NoError(t, change(db, writer))
				during := begin(t, db)
				for _, reader := range []any{before, during, writer} {
					checkSearches(t, db, reader, dns)
				}
				if end == "commit" {
					testutil.NoError(t, db.Commit(writer))
				} else {
					testutil.NoError(t, db.Rollback(writer))
				}
				testutil.NoError(t, db.Compact())
				for _, reader := range []any{before, during, begin(t, db), nil} {
					checkSearches(t, db, reader, dns)
				}
			})
		}
	}
}

// Searches that run beside writes always find a user that moves back and forth
// exactly once.
func TestSearchFindsMovingUserOnce(t *testing.T) {
	db, _ := openPeople(t, t.TempDir())
	places := []string{alice, "uid=alice,ou=many," + base}
	done := make(chan error)
	go func() {
		var err error
		for i := 0; i < 300 && err == nil; i++ {
			err = storage.Update(db, func(tx any) error {
				return errors.Join(db.Delete(tx, places[i%2]), putPerson(db, tx, places[(i+1)%2], "Mover"))
			})
		}
		done <- err
	}()
	indexed := equal("uid", "alice")
	filters := []*filter.Filter{indexed, filter.NewNotFilter(filter.NewNotFilter(indexed))} // no index answers NOT
	for {
		select {
		case err := <-done:
			testutil.NoError(t, err)
			return
		default:
		}
		for i, f := range filters {
			tx := testutil.Must(db.Begin())(t)
			if dns := found(t, db, tx, base, storage.ScopeSubtree, f); len(dns) != 1 {
				t.Errorf("filter %d found %q, want one entry", i, dns)
			}
			testutil.NoError(t, db.Rollback(tx))
		}
	}
}

// A search for one user of many must not read the others.
func TestSearchReadsOnlyCandidates(t *testing.T) {
	db, _ := openPeople(t, t.TempDir())
	tests := map[string]struct {
		filter *filter.Filter
		want   int
	}{
		"one user":               {equal("uid", "user7"), 1},
		"one user of a class":    {filter.NewAndFilter(equal("objectclass", "person"), equal("uid", "USER7")), 1},
		"nobody":                 {equal("uid", "nobody"), 0},
		"start of a name":        {startsWith("uid", "user29"), 11},
		"one of two":             {filter.NewOrFilter(equal("uid", "user7"), equal("uid", "user8")), 2},
		"one in another scope":   {equal("uid", "deep"), 0},
		"class without an index": {filter.NewAndFilter(filter.NewPresentFilter("mail"), equal("uid", "user7")), 1},
	}
	for name, tt := range tests {
		t.Run(name, func(t *testing.T) {
			iter := db.SearchByFilter(nil, "ou=many,"+base, storage.ScopeOneLevel, tt.filter)
			defer iter.Close()
			testutil.Equal(t, "entries read", countIteratorResults(iter), tt.want)
			testutil.NoError(t, iter.Error())
		})
	}
}

// Many entries can share a value, for example the members of a group. Their keys
// then fill many pages of the index.
func TestSharedValuesFillManyIndexPages(t *testing.T) {
	db := openTestDB(t, t.TempDir(), storage.DefaultEngineOptions())
	const all, shared = 2000, 400
	dn := func(i int) string { return fmt.Sprintf("uid=u%d,%s", i, people) }
	commit(t, db, func(tx any) error {
		for i := range all {
			// The entries with the shared value lie between others in the index.
			name := fmt.Sprintf("%c other %d", 'a'+rune(i%26), i)
			if i%(all/shared) == 0 {
				name = "Shared Name"
			}
			if err := putPerson(db, tx, dn(i), name); err != nil {
				return err
			}
		}
		return nil
	})
	check := func(want int) {
		t.Helper()
		for name, f := range map[string]*filter.Filter{"value": equal("cn", "shared name"), "start": startsWith("cn", "SHARED")} {
			iter := db.SearchByFilter(nil, base, storage.ScopeSubtree, f)
			testutil.Equal(t, name+": entries read", countIteratorResults(iter), want)
			testutil.NoError(t, iter.Error())
			iter.Close()
			testutil.Equal(t, name+": matches", len(found(t, db, nil, base, storage.ScopeSubtree, f)), want)
		}
	}
	check(shared)
	commit(t, db, func(tx any) error {
		for i := 0; i < all; i += 2 * all / shared {
			if err := db.Delete(tx, dn(i)); err != nil {
				return err
			}
		}
		return nil
	})
	check(shared / 2)
}

// An index file of an earlier version has other keys. The database must not
// search in it.
func TestOldIndexFormatIsRebuilt(t *testing.T) {
	dir := t.TempDir()
	db, dns := openPeople(t, dir)
	closeTestDB(t, db)

	pages := testutil.Must(storage.OpenPageManager(filepath.Join(dir, IndexFileName), storage.DefaultOptions()))(t)
	for id := storage.PageID(1); uint64(id) < pages.TotalPages(); id++ {
		page := testutil.Must(pages.ReadPage(id))(t)
		if page.Header.PageType != storage.PageTypeAttrIndex || page.Data[0] != index.MetadataPageType {
			continue
		}
		page.Data[0] = 0xAA
		testutil.NoError(t, pages.WritePage(page))
	}
	testutil.Close(t, pages)

	reader := openTestDB(t, dir, storage.DefaultEngineOptions().WithReadOnly(true))
	checkSearches(t, reader, nil, dns)
	closeTestDB(t, reader)
	checkSearches(t, openTestDB(t, dir, storage.DefaultEngineOptions()), nil, dns)
}

// A new index must hold the entries that exist, also those of an open
// transaction.
func TestNewIndexHoldsExistingEntries(t *testing.T) {
	db, _ := openPeople(t, t.TempDir())
	put := func(tx any, dn, number string) error {
		entry := person(dn, "x")
		entry.SetStringAttribute("employeenumber", number)
		return db.Put(tx, entry)
	}
	commit(t, db, func(tx any) error { return put(tx, alice, "A7") })
	writer := testutil.Must(db.Begin())(t)
	testutil.NoError(t, put(writer, "uid=late,"+people, "a7"))
	testutil.NoError(t, db.CreateIndex("employeeNumber", storage.IndexEquality))
	testutil.NoError(t, db.Commit(writer))

	iter := db.SearchByFilter(nil, base, storage.ScopeSubtree, equal("employeenumber", "a7"))
	defer iter.Close()
	testutil.Equal(t, "entries read", countIteratorResults(iter), 2)
}
