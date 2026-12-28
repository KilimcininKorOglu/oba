package engine

import (
	"bytes"
	"encoding/binary"
	"errors"
	"testing"

	"github.com/KilimcininKorOglu/oba/internal/storage"
	"github.com/KilimcininKorOglu/oba/internal/testutil"
)

// streamed returns the present content of db as another server gets it.
func streamed(t *testing.T, db *ObaDB) []byte {
	t.Helper()
	image, err := db.Image()
	testutil.NoError(t, err)
	var stream bytes.Buffer
	_, err = image.WriteTo(&stream)
	testutil.NoError(t, err)
	return stream.Bytes()
}

// A server takes over the content of another one. Both encrypt their files with
// their own key.
func TestImageReplacesContent(t *testing.T) {
	source := openTestDB(t, t.TempDir(), storage.DefaultEngineOptions().WithEncryptionKey(newTestKey(t)))
	want := manyEntries(300)
	want[testDN] = testPhoto(2*imageBatchSize, 'a')
	putAll(t, source, want)
	testutil.NoError(t, storage.Update(source, func(tx any) error { return source.SetValue(tx, positionName, []byte("7")) }))
	stream := streamed(t, source)

	opts := storage.DefaultEngineOptions().WithEncryptionKey(newTestKey(t))
	dir := t.TempDir()
	db := openTestDB(t, dir, opts)
	putAll(t, db, map[string][]byte{"uid=old,ou=people,dc=example,dc=com": []byte("old"), testDN: []byte("old")})
	testutil.NoError(t, storage.Update(db, func(tx any) error { return db.SetValue(tx, "old", []byte("x")) }))

	image, err := ReadImage(bytes.NewReader(stream))
	testutil.NoError(t, err)
	value, exists := image.Value(positionName)
	testutil.Equal(t, "position of the image", string(value), "7")
	testutil.Equal(t, "position exists", exists, true)
	testutil.NoError(t, db.Replace(image))

	check := func(db *ObaDB) {
		t.Helper()
		checkContent(t, db, want)
		checkUIDIndex(t, db, "old", 0)
		checkValue(t, db, positionName, "7")
		checkValue(t, db, "old", "")
	}
	check(db)
	check(openTestDB(t, crashCopy(t, dir), opts))

	// The database goes on with the new content.
	putPhoto(t, db, "uid=next,ou=people,dc=example,dc=com", []byte("n"))
	want["uid=next,ou=people,dc=example,dc=com"] = []byte("n")
	check(db)
	check(openTestDB(t, crashCopy(t, dir), opts))
}

// The image is sent while the server takes writes. The receiver applies those
// writes again, so the image must hold none of them and miss no deleted entry.
func TestImageKeepsItsMoment(t *testing.T) {
	db := openTestDB(t, t.TempDir(), storage.DefaultEngineOptions())
	want := manyEntries(20)
	putAll(t, db, want)
	image, err := db.Image()
	testutil.NoError(t, err)

	for dn := range want {
		deleteTestEntry(t, db, dn)
	}
	putPhoto(t, db, testDN, []byte("later"))
	testutil.NoError(t, storage.Update(db, func(tx any) error { return db.SetValue(tx, "later", []byte("x")) }))

	other := openTestDB(t, t.TempDir(), storage.DefaultEngineOptions())
	testutil.NoError(t, other.Replace(image))
	checkContent(t, other, want)
	checkValue(t, other, "later", "")
}

// A uid is unique also among the entries that came with an image.
func TestImageBringsItsUIDs(t *testing.T) {
	source := openTestDB(t, t.TempDir(), storage.DefaultEngineOptions())
	putPhoto(t, source, "uid=taken,ou=users,dc=example,dc=com", nil)
	image, err := source.Image()
	testutil.NoError(t, err)

	db := openTestDB(t, t.TempDir(), storage.DefaultEngineOptions())
	putPhoto(t, db, "uid=free,ou=users,dc=example,dc=com", nil)
	testutil.NoError(t, db.Replace(image))

	put := func(uid string) error {
		return storage.Update(db, func(tx any) error {
			return db.Put(tx, newPhotoEntry("uid="+uid+",ou=other,ou=users,dc=example,dc=com", nil))
		})
	}
	if err := put("taken"); !errors.Is(err, ErrUIDNotUnique) {
		t.Errorf("uid of the image: %v, want ErrUIDNotUnique", err)
	}
	testutil.NoError(t, put("free"))
	testutil.Equal(t, "entries", len(storedPhotos(t, db)), 2)
}

// A connection can break at each byte, and a peer can send anything.
func TestIncompleteImageIsRefused(t *testing.T) {
	db := openTestDB(t, t.TempDir(), storage.DefaultEngineOptions())
	putAll(t, db, manyEntries(3))
	stream := streamed(t, db)
	refuse := func(what string, stream []byte) {
		t.Helper()
		if _, err := ReadImage(bytes.NewReader(stream)); !errors.Is(err, ErrInvalidImage) {
			t.Errorf("%s: %v, want ErrInvalidImage", what, err)
		}
	}
	for size := range stream {
		refuse("cut stream", stream[:size])
	}
	refuse("huge part", binary.AppendUvarint(nil, 1<<62))
	refuse("wrong number of changes", append(stream[:len(stream)-1:len(stream)-1], 9))
	refuse("part longer than the stream", binary.AppendUvarint(nil, maxImagePart))

	part := func(change walChange) []byte {
		data := appendChange(nil, change)
		return append(append(binary.AppendUvarint(nil, uint64(len(data))), data...), 0, 1)
	}
	remove := walChange{op: changeDelete}
	remove.state.DN = testDN
	refuse("delete", part(remove))
	broken := walChange{op: changePut}
	broken.state.DN, broken.state.Data = testDN, []byte{0xff}
	refuse("entry that is not readable", part(broken))
}
