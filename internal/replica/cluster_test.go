package replica

import (
	"context"
	"errors"
	"fmt"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/KilimcininKorOglu/oba/internal/consensus"
	"github.com/KilimcininKorOglu/oba/internal/peer"
	"github.com/KilimcininKorOglu/oba/internal/storage"
	"github.com/KilimcininKorOglu/oba/internal/storage/engine"
	"github.com/KilimcininKorOglu/oba/internal/testutil"
)

const (
	testKind  = "test"
	countName = "count"
)

var errRefusedByTest = errors.New("test: the change is not allowed")

// testCluster runs servers that talk over real connections.
type testCluster struct {
	t         *testing.T
	authority peer.KeyPair
	first     consensus.Members
	servers   map[uint64]*clusterServer
}

type clusterServer struct {
	*Store
	db  *engine.ObaDB
	log *server
	dir string
}

var freeAddress = testutil.FreeAddr

func newCluster(t *testing.T, size uint64) *testCluster {
	t.Helper()
	c := &testCluster{t: t, authority: testutil.Must(peer.NewAuthority(time.Hour))(t), servers: map[uint64]*clusterServer{}}
	for id := range size {
		c.first = append(c.first, consensus.Member{ID: id + 1, Addr: freeAddress(t)})
	}
	for _, member := range c.first {
		c.start(member, t.TempDir(), false)
	}
	return c
}

func (c *testCluster) credentials(id uint64) *peer.Credentials {
	c.t.Helper()
	pair := testutil.Must(c.authority.Issue(id, time.Hour))(c.t)
	dir := c.t.TempDir()
	files := peer.Files{CA: filepath.Join(dir, "ca"), Cert: filepath.Join(dir, "cert"), Key: filepath.Join(dir, "key")}
	for path, data := range map[string][]byte{files.CA: c.authority.Cert, files.Cert: pair.Cert, files.Key: pair.Key} {
		testutil.NoError(c.t, os.WriteFile(path, data, 0o600))
	}
	return testutil.Must(peer.LoadCredentials(files))(c.t)
}

func (c *testCluster) start(member consensus.Member, dir string, join bool) *clusterServer {
	c.t.Helper()
	s, err := c.tryStart(member, dir, join)
	testutil.NoError(c.t, err)
	return s
}

func (c *testCluster) tryStart(member consensus.Member, dir string, join bool) (*clusterServer, error) {
	c.t.Helper()
	db := testutil.Must(engine.Open(dir, storage.DefaultEngineOptions()))(c.t)
	log := &server{t: c.t, dir: dir}
	store, err := OpenCluster(db, log, dir, nodeLog{c.t}, ClusterConfig{
		Listen: member.Addr, Address: member.Addr, Credentials: c.credentials(member.ID),
		Members: c.first, Join: join, Heartbeat: 20 * time.Millisecond, SnapshotInterval: 100,
	})
	if err != nil {
		return nil, errors.Join(err, db.Close())
	}
	log.Machine = store.Machine
	s := &clusterServer{Store: store, db: db, log: log, dir: dir}
	store.Handle(testKind, Service{Run: runTestChange, Errors: []error{errRefusedByTest, Exists, ErrReplyTooLarge}})
	store.AcceptRequests()
	c.servers[member.ID] = s
	c.t.Cleanup(s.stop)
	return s, nil
}

func (s *clusterServer) stop() {
	testutil.NoError(s.log.t, s.Close())
	if err := s.db.Close(); err != nil && !errors.Is(err, engine.ErrDatabaseClosed) {
		s.log.t.Error(err)
	}
}

// runTestChange counts, refuses, or adds the entry whose name it gets.
func runTestChange(ctx context.Context, w Writer, change []byte) error {
	store := w.(*requestWriter).store
	switch string(change) {
	case "refuse":
		return fmt.Errorf("%w: it says so", errRefusedByTest)
	case "count":
		return w.Write(ctx, countName, func() (Operation, error) {
			count, err := counted(store)
			return Set{Name: countName, Value: []byte(strconv.Itoa(count + 1))}, err
		})
	case "count and tell":
		return w.Write(ctx, countName, func() (Operation, error) {
			count, err := counted(store)
			next := strconv.Itoa(count + 1)
			return Answered{Operation: Set{Name: countName, Value: []byte(next)}, Reply: []byte("count " + next)}, err
		})
	case "tell too much":
		return w.Write(ctx, countName, func() (Operation, error) {
			return Answered{Operation: Set{Name: countName, Value: []byte("9")}, Reply: make([]byte, MaxReplySize+1)}, nil
		})
	}
	return w.Write(ctx, string(change), func() (Operation, error) {
		if _, err := store.db.Get(nil, string(change)); err == nil {
			return nil, Exists
		}
		return Add{Entry: newEntry(string(change)), Top: true}, nil
	})
}

func counted(store *Store) (int, error) {
	data, exists, err := store.Value(countName)
	if err != nil || !exists {
		return 0, err
	}
	return strconv.Atoi(string(data))
}

func (s *clusterServer) count(ctx context.Context) error {
	return s.change(ctx, "count")
}

func (s *clusterServer) change(ctx context.Context, change string) error {
	_, err := s.Submit(ctx, testKind, []byte(change))
	return err
}

func (c *testCluster) waitFor(what string, done func() bool) {
	c.t.Helper()
	for deadline := time.Now().Add(20 * time.Second); !done(); time.Sleep(10 * time.Millisecond) {
		if time.Now().After(deadline) {
			c.t.Fatalf("no %s after 20 seconds", what)
		}
	}
}

func (c *testCluster) leader() *clusterServer {
	c.t.Helper()
	var leader *clusterServer
	c.waitFor("leader", func() bool {
		for _, s := range c.servers {
			if s.Status().Ready {
				leader = s
			}
		}
		return leader != nil
	})
	return leader
}

func (c *testCluster) follower() *clusterServer {
	c.t.Helper()
	leader := c.leader().Status().ID
	for id, s := range c.servers {
		if id != leader {
			return s
		}
	}
	c.t.Fatal("no follower")
	return nil
}

// allJoined waits until the cluster knows that all members have the data.
func (c *testCluster) allJoined() {
	c.t.Helper()
	c.waitFor("record of all members", func() bool {
		status := c.leader().Status()
		for _, s := range c.servers {
			record, err := s.clusterRecord()
			testutil.NoError(c.t, err)
			if len(record.Joined) != len(status.Members) || s.identity.DataID() != record.ID {
				return false
			}
		}
		return true
	})
}

func (c *testCluster) votes(id uint64) bool {
	member, exists := c.leader().Status().Members.Find(id)
	return exists && !member.Learner
}

// docs/cluster-design.md, promise 3: a write works on whichever server it is
// sent to, and that server shows it at once.
func TestWritesWorkOnEveryServer(t *testing.T) {
	c := newCluster(t, 3)
	for id, s := range c.servers {
		dn := fmt.Sprintf("dc=server%d", id)
		testutil.NoError(t, s.change(t.Context(), dn))
		if _, err := s.db.Get(nil, dn); err != nil {
			t.Errorf("server %d does not show its own write: %v", id, err)
		}
	}
	// Each server gives the same error for the same reason.
	for id, s := range c.servers {
		if err := s.change(t.Context(), "dc=server1"); !errors.Is(err, Exists) {
			t.Errorf("server %d: error %v, want Exists", id, err)
		}
		err := s.change(t.Context(), "refuse")
		if !errors.Is(err, errRefusedByTest) || err.Error() != "test: the change is not allowed: it says so" {
			t.Errorf("server %d: error %v, want the refusal with its text", id, err)
		}
	}
	c.waitFor("equal content", func() bool {
		want := c.servers[1].log.content()
		return maps.Equal(want, c.servers[2].log.content()) && maps.Equal(want, c.servers[3].log.content())
	})
}

// A leader that still starts must not judge requests. They wait for it.
func TestRequestWaitsForAStartingLeader(t *testing.T) {
	c := newCluster(t, 3)
	leader, s := c.leader(), c.follower()
	leader.accepting.Store(false)
	done := make(chan error, 1)
	go func() { done <- s.count(t.Context()) }()
	select {
	case err := <-done:
		t.Fatalf("the starting leader answered %v", err)
	case <-time.After(300 * time.Millisecond):
	}
	testutil.Equal(t, "count before the start", testutil.Must(counted(leader.Store))(t), 0)
	leader.AcceptRequests()
	testutil.NoError(t, <-done)
	testutil.Equal(t, "count", testutil.Must(counted(leader.Store))(t), 1)
}

// lossy is a network that delivers a request and loses its answer.
type lossy struct {
	network
	losses atomic.Int32
}

func (l *lossy) Request(ctx context.Context, to consensus.Member, data []byte) ([]byte, bool, error) {
	answer, sent, err := l.network.Request(ctx, to, data)
	if err == nil && l.losses.Add(-1) >= 0 {
		return nil, true, errors.New("the answer got lost")
	}
	return answer, sent, err
}

// A request whose answer got lost is sent again and has one effect.
func TestLostAnswerHasOneEffect(t *testing.T) {
	c := newCluster(t, 3)
	s := c.follower()
	network := &lossy{network: s.network}
	network.losses.Store(3)
	s.network = network
	testutil.NoError(t, s.count(t.Context()))
	testutil.Equal(t, "count", testutil.Must(counted(s.Store))(t), 1)

	// The same holds for a request with an error as its first result.
	testutil.NoError(t, s.change(t.Context(), "dc=once"))
	network.losses.Store(1)
	testutil.NoError(t, s.change(t.Context(), "dc=twice"))

	// The reply is that of the only effect.
	network.losses.Store(2)
	testutil.Equal(t, "reply", string(testutil.Must(s.Submit(t.Context(), testKind, []byte("count and tell")))(t)), "count 2")
	testutil.Equal(t, "count", testutil.Must(counted(s.Store))(t), 2)
}

// docs/cluster-design.md, promises 1 and 2: a dead leader stops the writes only
// until the next election, and no confirmed write is lost.
func TestDeadLeaderLosesNothing(t *testing.T) {
	c := newCluster(t, 3)
	leader := c.leader()
	var confirmed, unknown atomic.Int64
	var clients sync.WaitGroup
	stop := make(chan struct{})
	for id, s := range c.servers {
		if s == leader {
			continue
		}
		for range 4 {
			clients.Go(func() {
				for {
					select {
					case <-stop:
						return
					default:
					}
					switch err := s.count(context.Background()); {
					case err == nil:
						confirmed.Add(1)
					case errors.Is(err, ErrUnknown):
						unknown.Add(1)
					default:
						t.Errorf("server %d: %v", id, err)
					}
				}
			})
		}
	}
	c.waitFor("writes before the crash", func() bool { return confirmed.Load() > 50 })
	leader.stop()
	delete(c.servers, leader.Status().ID)
	before := confirmed.Load()
	c.waitFor("writes after the crash", func() bool { return confirmed.Load() > before+50 })
	close(stop)
	clients.Wait()

	count := int64(testutil.Must(counted(c.leader().Store))(t))
	if low, high := confirmed.Load(), confirmed.Load()+unknown.Load(); count < low || count > high {
		t.Errorf("count = %d, want %d to %d", count, low, high)
	}
}

// docs/cluster-design.md, promise 6: servers come and go while clients write.
func TestMembersComeAndGo(t *testing.T) {
	c := newCluster(t, 3)
	c.allJoined()
	for range 300 { // More than the log keeps, so the new server needs the whole data.
		testutil.NoError(t, c.follower().count(t.Context()))
	}
	four := consensus.Member{ID: 4, Addr: freeAddress(t)}
	member := c.follower()
	joining := c.start(four, t.TempDir(), true)
	testutil.NoError(t, member.AddMember(t.Context(), four.ID, four.Addr))
	c.waitFor("vote of the new server", func() bool { return c.votes(4) })
	testutil.NoError(t, joining.count(t.Context()))
	testutil.Equal(t, "count on the new server", testutil.Must(counted(joining.Store))(t), 301)
	c.allJoined()

	// The leader itself can go too. It hands over first.
	old := c.leader()
	oldID := old.Status().ID
	testutil.NoError(t, old.RemoveMember(t.Context(), oldID))
	delete(c.servers, oldID)
	testutil.NoError(t, c.leader().count(t.Context()))
	if _, exists := c.leader().Status().Members.Find(oldID); exists {
		t.Error("the removed server is still a member")
	}
	ctx, cancel := context.WithTimeout(t.Context(), time.Second)
	defer cancel()
	if err := old.count(ctx); err == nil {
		t.Error("the removed server takes writes")
	}
	testutil.Equal(t, "count", testutil.Must(counted(c.leader().Store))(t), 302)
	leader, _ := c.leader().Status().Members.Find(c.leader().Status().ID)
	request := encodeRequest(request{kind: testKind, change: []byte("count")})
	if _, _, err := old.network.Request(t.Context(), leader, request); err == nil {
		t.Error("the leader answers the removed server")
	}

	// A removed server comes back as a new one.
	old.stop()
	back := consensus.Member{ID: oldID, Addr: freeAddress(t)}
	c.start(back, t.TempDir(), true)
	testutil.NoError(t, c.leader().AddMember(t.Context(), back.ID, back.Addr))
	c.waitFor("vote of the returned server", func() bool { return c.votes(oldID) })
}

func TestInvalidMemberChangesAreRefused(t *testing.T) {
	c := newCluster(t, 1)
	members := c.leader().Status().Members
	for name, change := range map[string]func() error{
		"no ID":           func() error { return c.servers[1].AddMember(t.Context(), 0, "x:1") },
		"no address":      func() error { return c.servers[1].AddMember(t.Context(), 2, "") },
		"the only server": func() error { return c.servers[1].RemoveMember(t.Context(), 1) },
	} {
		if err := change(); !errors.Is(err, ErrMemberRefused) {
			t.Errorf("%s: %v, want ErrMemberRefused", name, err)
		}
	}
	testutil.Equal(t, "members are the same", slices.Equal(members, c.leader().Status().Members), true)

	dir := t.TempDir()
	db := openDir(t, dir)
	single := testutil.Must(OpenSingle(db, &server{t: t}, dir, nodeLog{t}))(t)
	if err := single.AddMember(t.Context(), 2, "x:1"); !errors.Is(err, ErrMemberRefused) {
		t.Errorf("a server without a cluster port: %v, want ErrMemberRefused", err)
	}
	testutil.NoError(t, errors.Join(single.Close(), db.Close()))
}

// A member that lost its disk forgot what it confirmed. Its vote could remove a
// confirmed write, so the others refuse it until it is added again.
func TestMemberWithoutItsDataIsRefused(t *testing.T) {
	c := newCluster(t, 3)
	c.allJoined()
	testutil.NoError(t, c.follower().count(t.Context()))
	lost := c.follower()
	id := lost.Status().ID
	lost.stop()
	member, _ := c.first.Find(id)
	empty := c.start(member, t.TempDir(), false)
	time.Sleep(time.Second)
	testutil.Equal(t, "leader that the empty server knows", empty.Status().Leader, 0)
	testutil.Equal(t, "data of the empty server", empty.identity.DataID(), "")

	empty.stop()
	delete(c.servers, id)
	testutil.NoError(t, c.leader().RemoveMember(t.Context(), id))
	c.start(member, t.TempDir(), true)
	testutil.NoError(t, c.leader().AddMember(t.Context(), id, member.Addr))
	c.waitFor("vote of the server", func() bool { return c.votes(id) })
}

// A directory that lost only its log must not start as a new server.
// A joined member that comes without the ID of the data is refused for good. So no
// server, also not the leader, may count as joined before the ID is on its disk.
func TestJoinedServersHaveTheIDOnTheirDisk(t *testing.T) {
	c := &testCluster{t: t, authority: testutil.Must(peer.NewAuthority(time.Hour))(t), servers: map[uint64]*clusterServer{}}
	for id := range uint64(3) {
		c.first = append(c.first, consensus.Member{ID: id + 1, Addr: freeAddress(t)})
	}
	moveIdentity := func(s *clusterServer, dir string) {
		s.identity.mu.Lock()
		defer s.identity.mu.Unlock()
		s.identity.path = filepath.Join(dir, IdentityFileName)
	}
	for _, member := range c.first[:2] {
		// Two of three servers elect a leader, and neither can write the ID.
		moveIdentity(c.start(member, t.TempDir(), false), filepath.Join(t.TempDir(), "missing"))
	}
	var record clusterRecord
	c.waitFor("cluster record", func() bool {
		record = testutil.Must(c.leader().clusterRecord())(t)
		return record.ID != ""
	})
	for _, id := range record.Joined {
		testutil.Equal(t, fmt.Sprintf("ID on the disk of joined server %d", id), c.servers[id].identity.DataID(), record.ID)
	}

	for _, s := range c.servers {
		moveIdentity(s, s.dir)
	}
	c.start(c.first[2], t.TempDir(), false)
	c.allJoined()
}

func TestDirectoryWithoutItsLogDoesNotStart(t *testing.T) {
	c := newCluster(t, 3)
	c.allJoined()
	s := c.follower()
	id := s.Status().ID
	s.stop()
	for _, name := range testutil.Must(os.ReadDir(s.dir))(t) {
		if name.Name() != IdentityFileName {
			testutil.NoError(t, os.RemoveAll(filepath.Join(s.dir, name.Name())))
		}
	}
	member, _ := c.first.Find(id)
	if _, err := c.tryStart(member, s.dir, false); !errors.Is(err, ErrLostData) {
		t.Errorf("start = %v, want ErrLostData", err)
	}
	other := consensus.Member{ID: 9, Addr: member.Addr}
	if _, err := c.tryStart(other, c.leader().dir+"-none", false); err != nil {
		t.Errorf("a new directory: %v", err)
	}
}

// A server that moves to another address tells the cluster itself.
func TestServerWithANewAddress(t *testing.T) {
	c := newCluster(t, 3)
	c.allJoined()
	s := c.follower()
	moved := consensus.Member{ID: s.Status().ID, Addr: freeAddress(t)}
	s.stop()
	s = c.start(moved, s.dir, false)
	c.waitFor("new address", func() bool {
		member, _ := c.leader().Status().Members.Find(moved.ID)
		return member.Addr == moved.Addr
	})
	testutil.NoError(t, s.count(t.Context()))
}

// A single server becomes a cluster when a second one is added. It keeps its
// data.
func TestSingleServerBecomesACluster(t *testing.T) {
	dir := t.TempDir()
	db := openDir(t, dir)
	single := testutil.Must(OpenSingle(db, &server{t: t}, dir, nodeLog{t}))(t)
	fill(t, single)
	testutil.NoError(t, errors.Join(single.Close(), db.Close()))

	c := newCluster(t, 0)
	one := consensus.Member{ID: 1, Addr: freeAddress(t)}
	c.first = consensus.Members{one}
	first := c.start(one, dir, false)
	c.waitFor("address of the first server", func() bool { return first.Status().Members[0].Addr == one.Addr })
	two := consensus.Member{ID: 2, Addr: freeAddress(t)}
	second := c.start(two, t.TempDir(), true)
	testutil.NoError(t, first.AddMember(t.Context(), two.ID, two.Addr))
	c.waitFor("vote of the second server", func() bool { return c.votes(2) })
	testutil.NoError(t, second.count(t.Context()))
	if _, err := second.db.Get(nil, alice); err != nil {
		t.Errorf("old entry on the second server: %v", err)
	}
	testutil.Equal(t, "sole server", first.SoleServer(), 0)
}

// docs/cluster-design.md: a restored server is alone, and the servers with the
// data from before the restore cannot connect to it.
func TestRestoredServerIsAlone(t *testing.T) {
	c := newCluster(t, 2)
	c.allJoined()
	testutil.NoError(t, c.follower().count(t.Context()))
	s := c.leader()
	id := s.Status().ID
	oldID := s.identity.DataID()
	s.stop()
	testutil.NoError(t, os.WriteFile(filepath.Join(s.dir, RestoredFileName), nil, 0o600))
	member, _ := c.first.Find(id)
	restored := c.start(member, s.dir, false)
	if newID := restored.identity.DataID(); newID == "" || newID == oldID {
		t.Errorf("ID of the restored data = %q, want a new one before another server connects", newID)
	}
	testutil.NoError(t, restored.count(t.Context()))
	testutil.Equal(t, "sole server", restored.SoleServer(), id)
	testutil.NoError(t, restored.AddMember(t.Context(), 3-id, c.first[2-id].Addr))
	time.Sleep(time.Second)
	testutil.Equal(t, "the other server has its old data", c.servers[3-id].identity.DataID(), oldID)
	testutil.Equal(t, "vote of the server with old data", c.votes(3-id), false)
}

// docs/cluster-design.md: after a restore the other servers join with empty
// directories. They must get the entries of the backup, which no log holds, also
// when their configuration still names the first members.
func TestServerJoinsRestoredData(t *testing.T) {
	for name, join := range map[string]bool{"join": true, "peers": false} {
		t.Run(name, func(t *testing.T) { checkJoinOfRestoredData(t, join) })
	}
}

func checkJoinOfRestoredData(t *testing.T, join bool) {
	t.Helper()
	dir := t.TempDir()
	withMembers(t, dir, 1, consensus.Members{{ID: 1, Addr: "one.example.com:4445"}})
	testutil.NoError(t, os.WriteFile(filepath.Join(dir, RestoredFileName), nil, 0o600))

	c := newCluster(t, 0)
	one, two := consensus.Member{ID: 1, Addr: freeAddress(t)}, consensus.Member{ID: 2, Addr: freeAddress(t)}
	c.first = consensus.Members{one, two}
	first := c.start(one, dir, false)
	second := c.start(two, t.TempDir(), join)
	testutil.NoError(t, first.AddMember(t.Context(), two.ID, two.Addr))
	c.waitFor("vote of the second server", func() bool { return c.votes(2) })
	testutil.NoError(t, second.count(t.Context()))
	if _, err := second.db.Get(nil, alice); err != nil {
		t.Errorf("restored entry on the second server: %v", err)
	}
}
