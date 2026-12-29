package engine

import (
	"bytes"
	"errors"
	"testing"

	"github.com/KilimcininKorOglu/oba/internal/schema"
	"github.com/KilimcininKorOglu/oba/internal/storage"
	"github.com/KilimcininKorOglu/oba/internal/testutil"
)

const officeDefinition = "attributeTypes: ( 1.3.6.1.4.1.99999.1.1 NAME 'officeCode' EQUALITY caseIgnoreMatch SYNTAX 1.3.6.1.4.1.1466.115.121.1.15 )\n"

func setSchema(db *ObaDB, definitions string) error {
	return storage.Update(db, func(tx any) error { return db.SetValue(tx, SchemaValue, []byte(definitions)) })
}

func checkOffice(t *testing.T, what string, db *ObaDB, want bool) {
	t.Helper()
	testutil.Equal(t, what+": officeCode is defined", db.Schema().GetAttributeType("officeCode") != nil, want)
}

// docs/ldap-design.md: the schema follows the stored value at the start and with
// each change.
func TestSchemaFollowsItsValue(t *testing.T) {
	dir := t.TempDir()
	db := openTestDB(t, dir, storage.DefaultEngineOptions())
	checkOffice(t, "new database", db, false)
	tx := testutil.Must(db.Begin())(t)
	testutil.NoError(t, db.SetValue(tx, SchemaValue, []byte(officeDefinition)))
	checkOffice(t, "open transaction", db, false)
	testutil.NoError(t, db.Rollback(tx))
	checkOffice(t, "rollback", db, false)

	testutil.NoError(t, setSchema(db, officeDefinition))
	checkOffice(t, "commit", db, true)
	checkOffice(t, "crash", openTestDB(t, crashCopy(t, dir), storage.DefaultEngineOptions()), true)
	testutil.NoError(t, db.Checkpoint())
	checkOffice(t, "checkpoint", openTestDB(t, crashCopy(t, dir), storage.DefaultEngineOptions()), true)
}

// A value that gives no schema must not reach the disk, because the database
// could not open again.
func TestWrongSchemaIsNotStored(t *testing.T) {
	dir := t.TempDir()
	db := openTestDB(t, dir, storage.DefaultEngineOptions())
	testutil.NoError(t, setSchema(db, officeDefinition))
	if err := setSchema(db, "attributeTypes: ( 1.2.3 NAME 'x' SUP nothing )\n"); !errors.Is(err, schema.ErrDefinition) {
		t.Errorf("wrong schema = %v, want %v", err, schema.ErrDefinition)
	}
	for what, db := range map[string]*ObaDB{"refusal": db, "crash": openTestDB(t, crashCopy(t, dir), storage.DefaultEngineOptions())} {
		checkOffice(t, what, db, true)
		checkValue(t, db, SchemaValue, officeDefinition)
	}
}

// The rule of an own attribute makes the index keys, also after a restart and on
// a server that takes the content from another one.
func TestIndexesUseOwnDefinitions(t *testing.T) {
	dir := t.TempDir()
	db := openTestDB(t, dir, storage.DefaultEngineOptions())
	testutil.NoError(t, setSchema(db, officeDefinition))
	testutil.NoError(t, db.CreateIndex("officecode", storage.IndexEquality))
	entry := newPhotoEntry(testDN, nil)
	entry.SetStringAttribute("officecode", "Ankara  Merkez")
	testutil.NoError(t, storage.Update(db, func(tx any) error { return db.Put(tx, entry) }))

	other := openTestDB(t, t.TempDir(), storage.DefaultEngineOptions())
	testutil.NoError(t, other.CreateIndex("officecode", storage.IndexEquality))
	image := testutil.Must(ReadImage(bytes.NewReader(streamed(t, db))))(t)
	testutil.NoError(t, other.Replace(image))

	for what, db := range map[string]*ObaDB{
		"same database": db, "crash": openTestDB(t, crashCopy(t, dir), storage.DefaultEngineOptions()), "other server": other,
	} {
		checkOffice(t, what, db, true)
		iter := db.SearchByFilter(nil, "dc=example,dc=com", storage.ScopeSubtree, equal("officecode", "ankara merkez"))
		testutil.Equal(t, what+": entries found by the index", countIteratorResults(iter), 1)
		iter.Close()
	}
}

func TestImageWithWrongSchemaIsRefused(t *testing.T) {
	db := openTestDB(t, t.TempDir(), storage.DefaultEngineOptions())
	putPhoto(t, db, testDN, []byte("old"))
	source := openTestDB(t, t.TempDir(), storage.DefaultEngineOptions())
	testutil.NoError(t, setSchema(source, officeDefinition))
	stream := bytes.Replace(streamed(t, source), []byte("SYNTAX"), []byte("SINTAX"), 1)
	image := testutil.Must(ReadImage(bytes.NewReader(stream)))(t)
	if err := db.Replace(image); !errors.Is(err, ErrInvalidImage) {
		t.Errorf("Replace = %v, want %v", err, ErrInvalidImage)
	}
	checkOffice(t, "refused image", db, false)
	checkContent(t, db, map[string][]byte{testDN: []byte("old")})
}
