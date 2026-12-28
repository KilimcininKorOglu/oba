package engine

import (
	"errors"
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
