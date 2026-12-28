package raft

import (
	"errors"
	"slices"
	"strings"
	"testing"

	"github.com/KilimcininKorOglu/oba/internal/config"
	"github.com/KilimcininKorOglu/oba/internal/logging"
	"github.com/KilimcininKorOglu/oba/internal/storage"
	"github.com/KilimcininKorOglu/oba/internal/storage/engine"
	"github.com/KilimcininKorOglu/oba/internal/testutil"
)

// openNode returns the state machine of a node with real databases.
func openNode(t *testing.T) *ObaDBStateMachine {
	t.Helper()
	open := func() storage.StorageEngine {
		db := testutil.Must(engine.Open(t.TempDir(), storage.DefaultEngineOptions()))(t)
		t.Cleanup(func() { testutil.NoError(t, db.Close()) })
		return db
	}
	sm := NewObaDBStateMachine(open())
	sm.SetLogEngine(open())
	return sm
}

func putAll(t *testing.T, sm *ObaDBStateMachine, dbID uint8, entries ...*storage.Entry) {
	t.Helper()
	for _, entry := range entries {
		testutil.NoError(t, sm.Apply(testutil.Must(CreatePutCommandForDB(entry, dbID))(t)))
	}
}

func restoreUser(cn, uid string) *storage.Entry {
	entry := storage.NewEntry("cn=" + cn + ",ou=users,dc=example,dc=com")
	entry.SetStringAttribute("objectclass", "inetOrgPerson")
	entry.SetStringAttribute("uid", uid)
	return entry
}

func logLine(id uint64) *storage.Entry {
	entry := storage.NewEntry(logging.EntryDN(id))
	entry.SetStringAttribute("objectclass", "logEntry")
	return entry
}

// content returns the DN and uid of each entry, sorted.
func content(t *testing.T, db storage.StorageEngine) string {
	t.Helper()
	var lines []string
	testutil.NoError(t, forEachEntry(db, func(entry *storage.Entry) {
		line := entry.DN
		for _, uid := range entry.GetAttribute("uid") {
			line += "=" + string(uid)
		}
		lines = append(lines, line)
	}))
	slices.Sort(lines)
	return strings.Join(lines, " ")
}

// The caller of a cluster write learns that another user has the uid, and the
// node goes on.
func TestPutReportsTakenUID(t *testing.T) {
	db := testutil.Must(engine.Open(t.TempDir(), storage.DefaultEngineOptions()))(t)
	defer testutil.Close(t, db)
	const addr = "127.0.0.1:0"
	cb := testutil.Must(NewClusterBackend(&ClusterBackendConfig{
		Engine: db,
		ClusterConfig: &config.ClusterConfig{
			Enabled: true, NodeID: 1, RaftAddr: addr, DataDir: t.TempDir(),
			Peers: []config.PeerConfig{{ID: 1, Addr: addr}},
		},
	}))(t)
	testutil.NoError(t, cb.Start())
	defer cb.Stop()
	eventually(t, "a single node leads", cb.IsLeader)

	testutil.NoError(t, cb.Put(restoreUser("a", "one")))
	if err := cb.Put(restoreUser("b", "ONE")); !errors.Is(err, engine.ErrUIDNotUnique) {
		t.Errorf("second user with the uid: got %v, want engine.ErrUIDNotUnique", err)
	}
	testutil.NoError(t, cb.Put(restoreUser("c", "two")))
	testutil.Equal(t, "directory", content(t, db),
		"cn=a,ou=users,dc=example,dc=com=one cn=c,ou=users,dc=example,dc=com=two")
}

// A running node that was far behind gets the state of the leader: entries that
// the cluster deleted go, and two users can have exchanged their names, although
// a uid is unique at any time.
func TestRestoreReplacesDirectory(t *testing.T) {
	source, target := openNode(t), openNode(t)
	putAll(t, source, DBMain, restoreUser("a", "one"), restoreUser("b", "two"), restoreUser("new", "three"))
	putAll(t, target, DBMain, restoreUser("a", "two"), restoreUser("b", "one"), restoreUser("deleted", "three"))

	testutil.NoError(t, target.Restore(testutil.Must(source.Snapshot())(t)))
	testutil.Equal(t, "directory", content(t, target.mainEngine), content(t, source.mainEngine))
}

// lines returns a node that stored the log lines first to last and archived those
// up to archived.
func lines(t *testing.T, first, last, archived uint64) *ObaDBStateMachine {
	t.Helper()
	sm := openNode(t)
	for id := first; id <= last; id++ {
		putAll(t, sm, DBLog, logLine(id))
	}
	testutil.NoError(t, sm.DropLogs(archived))
	return sm
}

// A node keeps its log database over a restart, so it can hold newer lines than
// the snapshot. They must stay, and lines that it archived must not come back.
// Lines that only the sender archived must stay until the node archives them.
func TestRestoreMergesLogs(t *testing.T) {
	want := func(first, last uint64) string {
		var dns []string
		for id := first; id <= last; id++ {
			dns = append(dns, logging.EntryDN(id))
		}
		return strings.Join(append(dns, "ou=logs"), " ")
	}
	snapshot := testutil.Must(lines(t, 1, 6, 2).Snapshot())(t)
	for name, tt := range map[string]struct {
		node *ObaDBStateMachine
		want string
	}{
		"newer lines and more archived": {lines(t, 1, 7, 4), want(5, 7)},
		"far behind":                    {lines(t, 1, 3, 0), want(1, 6)},
		"new node":                      {openNode(t), want(3, 6)},
	} {
		testutil.NoError(t, tt.node.Restore(snapshot))
		testutil.Equal(t, "logs of a node: "+name, content(t, tt.node.logEngine), tt.want)
	}

	fresh := openNode(t)
	testutil.NoError(t, fresh.Restore(snapshot))
	testutil.Equal(t, "last missing line of a new node", testutil.Must(logging.Dropped(fresh.logEngine))(t), 2)
}

// After an administrator clears the logs, they must also go from a node that was
// away and learns of it only from a snapshot.
func TestRestoreClearsLogs(t *testing.T) {
	source, target := lines(t, 1, 5, 0), lines(t, 1, 3, 0)
	testutil.NoError(t, source.Apply(CreateDeleteCommandForDB(logging.EntryDN(5), DBLog)))
	putAll(t, source, DBLog, logLine(6))
	testutil.Equal(t, "logs after the clear", content(t, source.logEngine), "id=6,ou=logs ou=logs")

	testutil.NoError(t, target.Restore(testutil.Must(source.Snapshot())(t)))
	testutil.Equal(t, "logs of the other node", content(t, target.logEngine), "id=6,ou=logs ou=logs")
}
