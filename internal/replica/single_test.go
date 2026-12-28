package replica

import (
	"errors"
	"os"
	"path/filepath"
	"testing"

	"github.com/KilimcininKorOglu/oba/internal/consensus"
	"github.com/KilimcininKorOglu/oba/internal/storage"
	"github.com/KilimcininKorOglu/oba/internal/storage/engine"
	"github.com/KilimcininKorOglu/oba/internal/testutil"
)

// openDir opens the database of a data directory.
func openDir(t *testing.T, dir string) *engine.ObaDB {
	t.Helper()
	return testutil.Must(engine.Open(dir, storage.DefaultEngineOptions()))(t)
}

// withMembers creates data whose members are not only server 1.
func withMembers(t *testing.T, dir string, id uint64, members consensus.Members) {
	t.Helper()
	db := openDir(t, dir)
	store := testutil.Must(Open(db, &server{t: t}, consensus.Config{
		ID: id, LogPath: filepath.Join(dir, LogFileName), Transport: nowhere{}, Logger: nodeLog{t},
		Bootstrap: members, Heartbeat: DefaultHeartbeat, SnapshotInterval: 100,
	}))(t)
	if len(members) == 1 {
		fill(t, store)
	}
	testutil.NoError(t, store.Close())
	testutil.NoError(t, db.Close())
}

// docs/cluster-design.md: a stopped member of a cluster takes no local writes.
func TestSingleServerRefusesDataOfCluster(t *testing.T) {
	dir := t.TempDir()
	withMembers(t, dir, 1, consensus.Members{{ID: 1, Addr: "one.example.com:4445"}, {ID: 2, Addr: "two.example.com:4445"}})
	before := testutil.Must(os.ReadFile(filepath.Join(dir, LogFileName)))(t)
	db := openDir(t, dir)
	defer func() { testutil.NoError(t, db.Close()) }()
	if _, err := OpenSingle(db, &server{t: t}, dir, nodeLog{t}); !errors.Is(err, ErrHasMembers) {
		t.Errorf("OpenSingle() = %v, want %v", err, ErrHasMembers)
	}
	after := testutil.Must(os.ReadFile(filepath.Join(dir, LogFileName)))(t)
	testutil.Equal(t, "log", string(after), string(before))
}

// The last server of a former cluster keeps its ID and takes writes.
func TestLastServerKeepsItsID(t *testing.T) {
	dir := t.TempDir()
	withMembers(t, dir, 3, consensus.Members{{ID: 3, Addr: "three.example.com:4445"}})
	db := openDir(t, dir)
	defer func() { testutil.NoError(t, db.Close()) }()
	store := testutil.Must(OpenSingle(db, &server{t: t}, dir, nodeLog{t}))(t)
	testutil.Equal(t, "ID", store.SoleServer(), 3)
	testutil.NoError(t, write(store, alice, Delete{DN: alice}))
	testutil.NoError(t, store.Close())
	testutil.Equal(t, "leader after the end", store.Status().Leader, 0)
	testutil.Equal(t, "ready after the end", store.Status().Ready, false)
}

// docs/cluster-design.md: a restored database is the data of a new single server.
// The log that is in the directory belongs to other data.
func TestRestoredDataStartsOver(t *testing.T) {
	members := consensus.Members{{ID: 3, Addr: "three.example.com:4445"}}
	backup, dir := t.TempDir(), t.TempDir()
	withMembers(t, backup, 3, members)
	withMembers(t, dir, 1, append(consensus.Members{{ID: 1, Addr: "one.example.com:4445"}}, members...))
	for _, name := range []string{"data.oba", "index.oba", "wal.oba"} {
		data := testutil.Must(os.ReadFile(filepath.Join(backup, name)))(t)
		testutil.NoError(t, os.WriteFile(filepath.Join(dir, name), data, 0o600))
	}
	mark := filepath.Join(dir, RestoredFileName)
	testutil.NoError(t, os.WriteFile(mark, nil, 0o600))

	for _, uid := range []string{"bob", "carol"} { // The second start is a normal one.
		db := openDir(t, dir)
		store := testutil.Must(OpenSingle(db, &server{t: t}, dir, nodeLog{t}))(t)
		testutil.Equal(t, "ID", store.SoleServer(), 1)
		if _, err := db.Get(nil, alice); err != nil {
			t.Errorf("restored entry: %v", err)
		}
		testutil.NoError(t, write(store, user(uid).DN, Add{Entry: user(uid)}))
		testutil.NoError(t, store.Close())
		testutil.NoError(t, db.Close())
	}
	if _, err := os.Stat(mark); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("mark of the restore: %v, want it gone", err)
	}
}
