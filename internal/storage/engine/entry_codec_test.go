package engine

import (
	"errors"
	"fmt"
	"math/rand/v2"
	"reflect"
	"strings"
	"testing"

	"github.com/KilimcininKorOglu/oba/internal/storage"
)

func TestEntryCodecRoundTrip(t *testing.T) {
	entry := storage.NewEntry(testDN)
	entry.SetAttribute("cn", [][]byte{[]byte("First"), []byte("Second")})
	entry.SetAttribute("jpegphoto", [][]byte{testPhoto(20_000, 'x')})
	data, err := serializeEntry(entry)
	if err != nil {
		t.Fatalf("serializeEntry: %v", err)
	}
	got, err := deserializeEntry(testDN, data)
	if err != nil {
		t.Fatalf("deserializeEntry: %v", err)
	}
	if got.DN != testDN || !reflect.DeepEqual(got.Attributes, entry.Attributes) {
		t.Errorf("the decoded entry differs from the stored one")
	}
}

// Damaged data is an error. A part of an entry would look like a full one.
func TestDeserializeEntryRefusesDamagedData(t *testing.T) {
	entry := storage.NewEntry("cn=a")
	entry.SetAttribute("cn", [][]byte{[]byte("a"), []byte("b")})
	data, err := serializeEntry(entry)
	if err != nil {
		t.Fatalf("serializeEntry: %v", err)
	}
	for end := range len(data) {
		if _, err := deserializeEntry("cn=a", data[:end]); !errors.Is(err, ErrInvalidEntry) {
			t.Errorf("cut at %d: error = %v, want ErrInvalidEntry", end, err)
		}
	}
}

// A DN over the limit once stopped the process, because no index node could
// hold it.
func TestPutRefusesTooLongDN(t *testing.T) {
	db := openTestDB(t, t.TempDir(), storage.DefaultEngineOptions())
	putPhoto(t, db, testDN, []byte("old"))
	for _, size := range []int{MaxDNSize + 1, 5000, 100_000} {
		entry := newPhotoEntry("uid="+strings.Repeat("a", size-len("uid=")), nil)
		err := storage.Update(db, func(tx any) error { return db.Put(tx, entry) })
		if !errors.Is(err, ErrEntryTooLarge) {
			t.Errorf("DN of %d bytes: %v, want ErrEntryTooLarge", size, err)
		}
	}
	checkContent(t, db, map[string][]byte{testDN: []byte("old")})
}

// The longest DNs together with indexed values of any length must fit the
// indexes, in any order of writes and deletes.
func TestLongestDNsAndValuesFitIndexes(t *testing.T) {
	dir := t.TempDir()
	db := openTestDB(t, dir, storage.DefaultEngineOptions())
	random := rand.New(rand.NewPCG(1, 2))
	want := make(map[string][]byte)
	for i := range 120 {
		start := fmt.Sprintf("uid=%d-", random.Uint32())
		size := MaxDNSize
		if i%3 == 0 {
			size = len(start) + random.IntN(MaxDNSize-len(start))
		}
		dn := start + strings.Repeat("d", size-len(start))
		entry := newPhotoEntry(dn, []byte("p"))
		entry.SetStringAttribute("cn", strings.Repeat("c", random.IntN(5000))+"end")
		entry.SetStringAttribute("objectclass", "person")
		if err := storage.Update(db, func(tx any) error { return db.Put(tx, entry) }); err != nil {
			t.Fatalf("put %d: %v", i, err)
		}
		want[dn] = []byte("p")
	}
	for dn := range want {
		if len(want) == 60 {
			break
		}
		deleteTestEntry(t, db, dn)
		delete(want, dn)
	}
	checkContent(t, db, want)
	checkContent(t, openTestDB(t, crashCopy(t, dir), storage.DefaultEngineOptions()), want)
}

// The stored length of an attribute name has 16 bits.
func TestPutRefusesTooLongAttributeName(t *testing.T) {
	db := openTestDB(t, t.TempDir(), storage.DefaultEngineOptions())
	putPhoto(t, db, testDN, []byte("old"))

	entry := newPhotoEntry(testDN, []byte("new"))
	entry.Attributes[strings.Repeat("a", 1<<16)] = [][]byte{[]byte("value")}
	err := storage.Update(db, func(tx any) error { return db.Put(tx, entry) })
	if !errors.Is(err, ErrEntryTooLarge) {
		t.Errorf("Put = %v, want ErrEntryTooLarge", err)
	}
	checkContent(t, db, map[string][]byte{testDN: []byte("old")})
}
