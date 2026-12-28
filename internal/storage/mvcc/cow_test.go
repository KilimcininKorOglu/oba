// Package mvcc provides Multi-Version Concurrency Control components for ObaDB.
package mvcc

import (
	"path/filepath"
	"slices"
	"testing"

	"github.com/KilimcininKorOglu/oba/internal/storage"
	"github.com/KilimcininKorOglu/oba/internal/storage/tx"
	"github.com/KilimcininKorOglu/oba/internal/testutil"
)

// cowFixture is a CoW manager over pages that hold "original".
type cowFixture struct {
	pages *storage.PageManager
	wal   *storage.WAL
	txm   *tx.TxManager
	cow   *CoWManager
	ids   []storage.PageID
}

func newCowFixture(t *testing.T, pageCount int) *cowFixture {
	t.Helper()
	dir := t.TempDir()
	f := &cowFixture{}
	f.pages = testutil.Must(storage.OpenPageManager(filepath.Join(dir, "data.oba"), storage.DefaultOptions()))(t)
	t.Cleanup(func() { testutil.Close(t, f.pages) })
	f.wal = testutil.Must(storage.OpenWAL(filepath.Join(dir, "wal.oba")))(t)
	t.Cleanup(func() { testutil.Close(t, f.wal) })
	f.txm = tx.NewTxManager(f.wal)
	f.cow = NewCoWManager(f.pages, f.txm, f.wal)
	t.Cleanup(func() { testutil.Close(t, f.cow) })

	for range pageCount {
		id := testutil.Must(f.pages.AllocatePage(storage.PageTypeData))(t)
		page := testutil.Must(f.pages.ReadPage(id))(t)
		copy(page.Data, "original")
		testutil.NoError(t, f.pages.WritePage(page))
		f.ids = append(f.ids, id)
	}
	return f
}

func (f *cowFixture) begin(t *testing.T) *tx.Transaction {
	t.Helper()
	return testutil.Must(f.txm.Begin())(t)
}

// modify writes "modified" to the shadow of every page.
func (f *cowFixture) modify(t *testing.T, txn *tx.Transaction) {
	t.Helper()
	for _, id := range f.ids {
		shadow := testutil.Must(f.cow.ModifyPage(txn, id))(t)
		copy(shadow.Data, "modified")
		testutil.NoError(t, f.cow.WriteShadowPage(txn, id, shadow))
	}
}

// checkPages compares the content of every original page.
func (f *cowFixture) checkPages(t *testing.T, want string) {
	t.Helper()
	for _, id := range f.ids {
		checkPageText(t, testutil.Must(f.pages.ReadPage(id))(t), want)
	}
}

func checkPageText(t *testing.T, page *storage.Page, want string) {
	t.Helper()
	testutil.Equal(t, "page content", string(page.Data[:len(want)]), want)
}

func checkPageIDs(t *testing.T, name string, got []storage.PageID, want ...storage.PageID) {
	t.Helper()
	if !slices.Equal(got, want) {
		t.Errorf("%s = %v, want %v", name, got, want)
	}
}

// TestShadowManager_CreateShadow tests shadow page creation.
func TestShadowManager_CreateShadow(t *testing.T) {
	f := newCowFixture(t, 1)
	sm := NewShadowManager(f.pages)
	defer testutil.Close(t, sm)
	originalID, txID := f.ids[0], uint64(1)

	shadowID := testutil.Must(sm.CreateShadow(txID, originalID))(t)

	if shadowID == 0 || shadowID == originalID {
		t.Errorf("shadow ID = %d, want a new page", shadowID)
	}
	checkPageText(t, testutil.Must(f.pages.ReadPage(shadowID))(t), "original")
	testutil.Equal(t, "HasShadow", sm.HasShadow(originalID), true)
	testutil.Equal(t, "GetShadow", testutil.Must(sm.GetShadow(originalID))(t), shadowID)
	testutil.Equal(t, "GetOriginal", testutil.Must(sm.GetOriginal(shadowID))(t), originalID)
	checkPageIDs(t, "transaction shadows", sm.GetTransactionShadows(txID), shadowID)

	// The same transaction gets the same shadow again
	testutil.Equal(t, "second shadow", testutil.Must(sm.CreateShadow(txID, originalID))(t), shadowID)
}

// TestShadowManager_FreeShadow tests freeing shadow pages.
func TestShadowManager_FreeShadow(t *testing.T) {
	f := newCowFixture(t, 1)
	sm := NewShadowManager(f.pages)
	defer testutil.Close(t, sm)
	testutil.Must(sm.CreateShadow(1, f.ids[0]))(t)

	testutil.NoError(t, sm.FreeShadow(f.ids[0]))

	testutil.Equal(t, "HasShadow", sm.HasShadow(f.ids[0]), false)
	_, err := sm.GetShadow(f.ids[0])
	testutil.Equal(t, "GetShadow error", err, ErrShadowPageNotFound)
}

// TestShadowManager_FreeTransactionShadows tests freeing all shadows for a transaction.
func TestShadowManager_FreeTransactionShadows(t *testing.T) {
	f := newCowFixture(t, 3)
	sm := NewShadowManager(f.pages)
	defer testutil.Close(t, sm)
	for _, id := range f.ids {
		testutil.Must(sm.CreateShadow(1, id))(t)
	}
	testutil.Equal(t, "ShadowCount", sm.ShadowCount(), 3)

	testutil.NoError(t, sm.FreeTransactionShadows(1))

	testutil.Equal(t, "ShadowCount after free", sm.ShadowCount(), 0)
	for _, id := range f.ids {
		testutil.Equal(t, "HasShadow", sm.HasShadow(id), false)
	}
}

// TestCoWManager_GetPage tests reading pages through CoW manager.
func TestCoWManager_GetPage(t *testing.T) {
	f := newCowFixture(t, 1)
	txn := f.begin(t)

	checkPageText(t, testutil.Must(f.cow.GetPage(txn, f.ids[0]))(t), "original")
	checkPageIDs(t, "read set", txn.GetReadSet(), f.ids[0])
}

// TestCoWManager_ModifyPage tests that a change stays in the shadow page until
// the commit, also when the transaction changes the page again.
func TestCoWManager_ModifyPage(t *testing.T) {
	f := newCowFixture(t, 1)
	txn := f.begin(t)

	first := testutil.Must(f.cow.ModifyPage(txn, f.ids[0]))(t)
	checkPageText(t, first, "original")
	second := testutil.Must(f.cow.ModifyPage(txn, f.ids[0]))(t)
	testutil.Equal(t, "second shadow", second.Header.PageID, first.Header.PageID)

	for range 5 {
		f.modify(t, txn)
		f.checkPages(t, "original")
	}
	testutil.Equal(t, "ShadowCount", f.cow.ShadowCount(), 1)
	checkPageIDs(t, "write set", txn.GetWriteSet(), f.ids[0])
}

// TestCoWManager_OtherTransaction tests that a transaction neither sees nor
// changes the shadow page of another one.
func TestCoWManager_OtherTransaction(t *testing.T) {
	f := newCowFixture(t, 1)
	writer, other := f.begin(t), f.begin(t)
	f.modify(t, writer)

	checkPageText(t, testutil.Must(f.cow.GetPage(writer, f.ids[0]))(t), "modified")
	checkPageText(t, testutil.Must(f.cow.GetPage(other, f.ids[0]))(t), "original")

	_, err := f.cow.ModifyPage(other, f.ids[0])
	testutil.Equal(t, "ModifyPage error", err, ErrShadowPageExists)
	page := testutil.Must(f.pages.ReadPage(f.ids[0]))(t)
	testutil.Equal(t, "WriteShadowPage error", f.cow.WriteShadowPage(other, f.ids[0], page), ErrShadowPageNotFound)
	checkPageText(t, testutil.Must(f.cow.GetPage(writer, f.ids[0]))(t), "modified")
}

// TestCoWManager_CommitPages tests committing shadow pages.
func TestCoWManager_CommitPages(t *testing.T) {
	f := newCowFixture(t, 3)
	txn := f.begin(t)
	f.modify(t, txn)
	testutil.Equal(t, "ShadowCount", f.cow.ShadowCount(), 3)

	testutil.NoError(t, f.cow.CommitPages(txn))

	f.checkPages(t, "modified")
	testutil.Equal(t, "ShadowCount after commit", f.cow.ShadowCount(), 0)
}

// TestCoWManager_RollbackPages tests rolling back shadow pages.
func TestCoWManager_RollbackPages(t *testing.T) {
	f := newCowFixture(t, 1)
	txn := f.begin(t)
	f.modify(t, txn)
	testutil.Equal(t, "ShadowCount", f.cow.ShadowCount(), 1)

	testutil.NoError(t, f.cow.RollbackPages(txn))

	f.checkPages(t, "original")
	testutil.Equal(t, "ShadowCount after rollback", f.cow.ShadowCount(), 0)
}

// TestCoWManager_ErrorCases tests various error conditions.
func TestCoWManager_ErrorCases(t *testing.T) {
	f := newCowFixture(t, 1)
	check := func(txn *tx.Transaction, want error) {
		t.Helper()
		_, err := f.cow.GetPage(txn, 1)
		testutil.Equal(t, "GetPage error", err, want)
		_, err = f.cow.ModifyPage(txn, 1)
		testutil.Equal(t, "ModifyPage error", err, want)
		testutil.Equal(t, "CommitPages error", f.cow.CommitPages(txn), want)
	}
	check(nil, ErrTransactionNil)

	finished := f.begin(t)
	testutil.NoError(t, f.txm.Commit(finished))
	check(finished, ErrTransactionNotActive)

	testutil.NoError(t, f.cow.Close())
	check(f.begin(t), ErrCoWManagerClosed)
}

// TestShadowManager_ErrorCases tests shadow manager error conditions.
func TestShadowManager_ErrorCases(t *testing.T) {
	sm := NewShadowManager(newCowFixture(t, 0).pages)

	_, err := sm.GetShadow(999)
	testutil.Equal(t, "GetShadow error", err, ErrShadowPageNotFound)
	_, err = sm.GetOriginal(999)
	testutil.Equal(t, "GetOriginal error", err, ErrShadowPageNotFound)
	testutil.Equal(t, "FreeShadow error", sm.FreeShadow(999), ErrShadowPageNotFound)

	testutil.NoError(t, sm.Close())
	_, err = sm.CreateShadow(1, 1)
	testutil.Equal(t, "CreateShadow error after close", err, ErrShadowManagerClosed)
	_, err = sm.GetShadow(1)
	testutil.Equal(t, "GetShadow error after close", err, ErrShadowManagerClosed)
}
