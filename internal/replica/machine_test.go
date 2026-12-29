package replica

import (
	"bytes"
	"encoding/binary"
	"errors"
	"fmt"
	"maps"
	"math/rand/v2"
	"os"
	"slices"
	"strings"
	"testing"

	"github.com/KilimcininKorOglu/oba/internal/consensus"
	"github.com/KilimcininKorOglu/oba/internal/crypto"
	"github.com/KilimcininKorOglu/oba/internal/schema"
	"github.com/KilimcininKorOglu/oba/internal/storage"
	"github.com/KilimcininKorOglu/oba/internal/storage/engine"
	"github.com/KilimcininKorOglu/oba/internal/storage/stream"
	"github.com/KilimcininKorOglu/oba/internal/testutil"
)

const (
	base   = "dc=example,dc=com"
	users  = "ou=users," + base
	groups = "ou=groups," + base
	alice  = "uid=alice," + users
)

// server is one database with its machine.
type server struct {
	*Machine
	t        *testing.T
	dir      string
	opts     storage.EngineOptions
	index    uint64
	changes  []Changes
	replaced int
}

func (s *server) Changed(changes Changes) { s.changes = append(s.changes, changes) }
func (s *server) Replaced()               { s.replaced++ }

// open starts a server on a directory. Each server has its own key, because the
// content must be equal, not the files.
func open(t *testing.T, dir string, key []byte) *server {
	t.Helper()
	s := &server{t: t, dir: dir, opts: storage.DefaultEngineOptions().WithEncryptionKey(key)}
	db := testutil.Must(engine.Open(dir, s.opts))(t)
	t.Cleanup(func() { testutil.NoError(t, db.Close()) })
	s.Machine = testutil.Must(NewMachine(db, s))(t)
	position, _, err := s.State()
	testutil.NoError(t, err)
	s.index = position.Index
	return s
}

func newServer(t *testing.T) *server {
	t.Helper()
	return open(t, t.TempDir(), testutil.Must(crypto.GenerateKey())(t))
}

// crash returns a server on the files as a killed process leaves them.
func (s *server) crash() *server {
	s.t.Helper()
	dir := s.t.TempDir()
	testutil.NoError(s.t, os.CopyFS(dir, os.DirFS(s.dir)))
	return open(s.t, dir, s.opts.EncryptionKey)
}

func idOf(n uint64) (id RequestID) {
	binary.BigEndian.PutUint64(id[:], n)
	return id
}

// send applies a command with its own request ID.
func (s *server) send(operation Operation) Refusal {
	s.t.Helper()
	return s.sendAs(idOf(s.index+1), operation)
}

func (s *server) sendAs(id RequestID, operation Operation) Refusal {
	s.t.Helper()
	s.index++
	results, err := s.Apply([]consensus.Applied{{
		Position: consensus.Position{Index: s.index, Term: 1},
		Command:  Command{ID: id, Operation: operation}.Encode(),
	}})
	testutil.NoError(s.t, err)
	position, _, err := s.State()
	testutil.NoError(s.t, err)
	testutil.Equal(s.t, "applied index", position.Index, s.index)
	return results[0].(Refusal)
}

func (s *server) accept(operations ...Operation) {
	s.t.Helper()
	for _, operation := range operations {
		testutil.Equal(s.t, fmt.Sprintf("answer to %T", operation), s.send(operation), Accepted)
	}
}

// content returns all entries by their written names, and the values that are no
// bookkeeping.
func (s *server) content() map[string]string {
	s.t.Helper()
	found := make(map[string]string)
	entries := s.db.SearchByDN(nil, "", storage.ScopeSubtree)
	defer entries.Close()
	for entries.Next() {
		entry := entries.Entry()
		var text strings.Builder
		fmt.Fprintf(&text, "key=%s;", entry.Key)
		for _, name := range slices.Sorted(maps.Keys(entry.Attributes)) {
			if name == ChangeIndexAttribute {
				continue // See history_test.go.
			}
			fmt.Fprintf(&text, "%s=%s;", name, bytes.Join(entry.Attributes[name], []byte("|")))
		}
		found[entry.DN] = text.String()
	}
	testutil.NoError(s.t, entries.Error())
	for _, prefix := range []string{setPrefix, loginPrefix} {
		for name, value := range testutil.Must(s.db.Values(prefix))(s.t) {
			found[name] = string(value)
		}
	}
	return found
}

// refuse checks the answer and that nothing changed.
func (s *server) refuse(want Refusal, operation Operation) {
	s.t.Helper()
	before, changes := s.content(), len(s.changes)
	testutil.Equal(s.t, fmt.Sprintf("answer to %T", operation), s.send(operation), want)
	testutil.Equal(s.t, "reported changes", len(s.changes), changes)
	if after := s.content(); !maps.Equal(before, after) {
		s.t.Errorf("%T was refused and changed the content from %v to %v", operation, before, after)
	}
}

func newEntry(dn string, attributes ...string) *storage.Entry {
	entry := storage.NewEntry(dn)
	for i := 0; i < len(attributes); i += 2 {
		entry.SetStringAttribute(attributes[i], attributes[i+1])
	}
	return entry
}

// keyOf returns the key of a DN of the test.
func keyOf(dn string) schema.Key {
	name, err := schema.Default().ParseDN(dn)
	if err != nil {
		panic(err)
	}
	return name.Key()
}

func user(uid string) *storage.Entry { return newEntry("uid="+uid+","+users, "uid", uid) }

// newDirectory returns a server with alice.
func newDirectory(t *testing.T) *server {
	t.Helper()
	s := newServer(t)
	s.accept(Add{Entry: newEntry(base), Top: true}, Add{Entry: newEntry(users)},
		Add{Entry: newEntry(groups)}, Add{Entry: user("alice")})
	return s
}

func TestAcceptedCommands(t *testing.T) {
	s := newDirectory(t)
	s.changes = nil
	s.accept(
		Modify{Entry: newEntry("UID=Alice, "+users, "uid", "alice", "cn", "Alice")},
		Add{Entry: user("bob")},
		SetLogin{Key: alice, State: []byte("2")},
		Set{Name: "acl", Value: []byte("rules")},
		Move{DN: alice, Entry: newEntry("uid=anna,"+users, "uid", "anna")},
		Delete{DN: "uid=bob," + users},
	)
	want := map[string]string{
		base: "key=" + base + ";", users: "key=" + users + ";", groups: "key=" + groups + ";",
		"uid=anna," + users: "key=uid=anna," + users + ";uid=anna;",
		"set/acl":           "rules", "login/uid=anna," + users: "2",
	}
	if got := s.content(); !maps.Equal(got, want) {
		t.Errorf("content %v, want %v", got, want)
	}
	testutil.Equal(t, "login of anna", string(testutil.Must(s.Login("uid=anna,"+users))(t)), "2")

	var operations []stream.OperationType
	for _, change := range s.changes {
		for _, event := range change.Entries {
			operations = append(operations, event.Operation)
		}
	}
	if want := []stream.OperationType{stream.OpUpdate, stream.OpInsert, stream.OpModifyDN, stream.OpDelete}; !slices.Equal(operations, want) {
		t.Errorf("events %v, want %v", operations, want)
	}
	// A new user with the old name must not start with its failed logins.
	s.accept(Set{Name: "acl"}, Delete{DN: "uid=anna," + users})
	testutil.Equal(t, "content after the deletes", len(s.content()), 3)
	s.accept(Add{Entry: user("anna")}, SetLogin{Key: "uid=anna," + users, State: []byte("1")}, SetLogin{Key: "uid=anna," + users})
	testutil.Equal(t, "content after a login", len(s.content()), 4)
}

func TestRefusedCommandsChangeNothing(t *testing.T) {
	s := newDirectory(t)
	s.accept(Add{Entry: user("bob")}, Add{Entry: newEntry("cn=dup,"+groups, "uid", "alice")},
		Add{Entry: newEntry("cn=link,"+groups, "objectclass", "alias")},
		SetLogin{Key: alice, State: []byte("1")})
	huge := newEntry("cn=huge,"+groups, "photo", strings.Repeat("x", engine.MaxEntrySize))
	for _, tt := range []struct {
		want      Refusal
		operation Operation
	}{
		{Exists, Add{Entry: user("alice")}},
		{NoParent, Add{Entry: newEntry("cn=a,ou=missing," + base)}},
		{NoParent, Add{Entry: newEntry("dc=other")}},
		{UIDTaken, Add{Entry: newEntry("cn=other,"+users, "uid", "alice")}},
		{InvalidDN, Add{Entry: newEntry("nothing")}},
		{InvalidDN, Add{Entry: newEntry("cn=a,," + groups)}},
		{InvalidDN, Add{Entry: newEntry("unknownType=a," + groups)}},
		{InvalidDN, Move{DN: alice, Entry: newEntry("uid=a+uid=b," + users)}},
		{InvalidDN, Modify{Entry: newEntry("uid=alice,," + users)}},
		{Exists, Add{Entry: newEntry("0.9.2342.19200300.100.1.1=#0405616C696365,OU=Users," + base)}},
		{TooLarge, Add{Entry: newEntry("cn=" + strings.Repeat("a", engine.MaxDNSize) + "," + groups)}},
		{TooLarge, Add{Entry: huge}},
		{NotFound, Modify{Entry: user("carol")}},
		{UIDTaken, Modify{Entry: newEntry(alice, "uid", "bob")}},
		{NotFound, Delete{DN: "uid=carol," + users}},
		{HasChildren, Delete{DN: users}},
		{InvalidDN, Delete{DN: ""}},
		{NotFound, Move{DN: "uid=carol," + users, Entry: user("dora")}},
		{Exists, Move{DN: alice, Entry: user("bob")}},
		{NoParent, Move{DN: alice, Entry: newEntry("uid=alice,ou=missing," + base)}},
		{BelowAlias, Add{Entry: newEntry("cn=a,cn=link," + groups)}},
		{BelowAlias, Move{DN: alice, Entry: newEntry("uid=alice,cn=link," + groups)}},
		{BelowItself, Move{DN: users, Entry: newEntry("ou=users," + users)}},
		{UIDTaken, Move{DN: "cn=dup," + groups, Entry: newEntry("cn=dup,"+users, "uid", "alice")}},
		{NotFound, SetLogin{Key: "uid=carol," + users, State: []byte("1")}},
	} {
		s.refuse(tt.want, tt.operation)
	}
}

// checkNames checks the written names of all entries.
func (s *server) checkNames(want ...string) {
	s.t.Helper()
	var got []string
	entries := s.db.SearchByDN(nil, "", storage.ScopeSubtree)
	defer entries.Close()
	for entries.Next() {
		got = append(got, entries.Entry().DN)
	}
	testutil.NoError(s.t, entries.Error())
	slices.Sort(got)
	if want = slices.Sorted(slices.Values(want)); !slices.Equal(got, want) {
		s.t.Errorf("names %q, want %q", got, want)
	}
}

// An entry shows its name as it was written, and above it the names of the
// entries there, whatever spelling the command used for them.
func TestWrittenNames(t *testing.T) {
	s := newServer(t)
	s.accept(
		Add{Entry: newEntry("dc=Example, DC=com"), Top: true},
		Add{Entry: newEntry("ou=Sales,dc=EXAMPLE,dc=com")},
		Add{Entry: newEntry(`UID = Ayse.Celik + employeeNumber=007 , 2.5.4.11=sales,dc=example,dc=com`)},
		Add{Entry: newEntry(`cn=a\2C b,employeeNumber=007+uid=ayse.celik,ou=sales,dc=example,dc=com`)},
	)
	s.checkNames("dc=Example,DC=com", "ou=Sales,dc=Example,DC=com",
		"UID=Ayse.Celik+employeeNumber=007,ou=Sales,dc=Example,DC=com",
		`cn=a\2C b,UID=Ayse.Celik+employeeNumber=007,ou=Sales,dc=Example,DC=com`)

	// Only a Move changes the spelling.
	s.accept(Modify{Entry: newEntry("OU=SALES,dc=example,dc=com", "ou", "Sales")})
	s.changes = nil
	s.accept(Move{DN: "ou=sales,dc=example,dc=com", Entry: newEntry("OU=SALES,dc=example,dc=com")})
	names := []string{"dc=Example,DC=com", "OU=SALES,dc=Example,DC=com",
		"UID=Ayse.Celik+employeeNumber=007,OU=SALES,dc=Example,DC=com",
		`cn=a\2C b,UID=Ayse.Celik+employeeNumber=007,OU=SALES,dc=Example,DC=com`}
	s.checkNames(names...)
	testutil.Equal(t, "events of a new spelling", len(s.changes[0].Entries), 3)
	testutil.NoError(t, s.Sync())
	s.crash().checkNames(names...)

	s.accept(Delete{DN: `cn=A\, B,uid=ayse.celik+employeeNumber=007,ou=sales,dc=example,dc=com`})
	last := s.changes[len(s.changes)-1].Entries[0]
	testutil.Equal(t, "name in the event of a delete", last.DN, names[3])
}

// The key of a number is no DN, so a second parse of it finds another entry.
func TestMoveOfANameWithANumber(t *testing.T) {
	s := newDirectory(t)
	s.accept(Add{Entry: newEntry("uidNumber=5," + groups)}, Add{Entry: newEntry("cn=a,uidNumber=5," + groups)},
		SetLogin{Key: keyOf("cn=a,uidNumber=5," + groups), State: []byte("3")})
	s.accept(Move{DN: "uidNumber=5," + groups, Entry: newEntry("uidNumber=17," + users)})
	s.checkNames(base, users, groups, alice, "uidNumber=17,"+users, "cn=a,uidNumber=17,"+users)
	moved := testutil.Must(s.db.Get(nil, "CN=A,uidNumber=17,"+users))(t)
	testutil.Equal(t, "login", string(testutil.Must(s.Login(moved.Key))(t)), "3")
	s.accept(Delete{DN: moved.DN}, Delete{DN: "uidNumber=17," + users})
	s.checkNames(base, users, groups, alice)
}

// A batch sees its own changes, and a refused part takes back all of it.
func TestBatchIsAllOrNothing(t *testing.T) {
	s := newServer(t)
	s.accept(Batch{Add{Entry: newEntry(base), Top: true}, Add{Entry: newEntry(users)}, Add{Entry: user("alice")}})
	before := s.content()
	refused := Batch{SetLogin{Key: alice, State: []byte("1")}, Delete{DN: alice}, Add{Entry: newEntry("cn=a," + groups)}}
	testutil.Equal(t, "answer", s.send(refused), NoParent)
	if after := s.content(); !maps.Equal(before, after) {
		t.Errorf("content %v, want %v", after, before)
	}
}

// A move takes everything below the entry with it, or nothing.
func TestMoveOfATree(t *testing.T) {
	s := newDirectory(t)
	team, member := "ou=team,"+base, "cn=smith\\, a,ou=team,"+base
	s.accept(Add{Entry: newEntry(team)}, Add{Entry: newEntry(member, "uid", "smith")},
		Add{Entry: newEntry("cn=phone,"+member, "uid", "phone")},
		SetLogin{Key: keyOf(member), State: []byte("4")})

	s.changes = nil
	s.accept(Move{DN: team, Entry: newEntry("ou=staff,"+groups, "ou", "staff")})
	content := s.content()
	moved := "cn=smith\\, a,ou=staff," + groups
	testutil.Equal(t, "entries and values", len(content), 8)
	testutil.Equal(t, "child", content[moved], fmt.Sprintf("key=%s;uid=smith;", keyOf(moved)))
	testutil.Equal(t, "grandchild", content["cn=phone,"+moved], fmt.Sprintf("key=%s;uid=phone;", keyOf("cn=phone,"+moved)))
	testutil.Equal(t, "login of the child", content[loginName(keyOf(moved))], "4")
	testutil.Equal(t, "events", len(s.changes[0].Entries), 3)
	for _, event := range s.changes[0].Entries {
		if !strings.HasSuffix(event.OldDN, team) || !strings.HasSuffix(event.DN, "ou=staff,"+groups) {
			t.Errorf("event from %s to %s", event.OldDN, event.DN)
		}
	}

	// Only the last of three entries has a uid that is taken in the new place.
	s.accept(Add{Entry: user("phone")})
	s.refuse(UIDTaken, Move{DN: "ou=staff," + groups, Entry: newEntry("ou=staff," + users)})
	s.accept(Delete{DN: "uid=phone," + users}, Move{DN: "ou=staff," + groups, Entry: newEntry("ou=staff," + users)})

	// The first entry of the directory has no parent and can still get a name.
	s.accept(Move{DN: base, Entry: newEntry("dc=renamed,dc=com")})
	testutil.Equal(t, "alice after the rename", s.content()["uid=alice,ou=users,dc=renamed,dc=com"] != "", true)
}

// The new name ends like the old DN, but its comma belongs to the value.
func TestMoveToANameWithAComma(t *testing.T) {
	s := newDirectory(t)
	target := "cn=x\\,ou=users," + base
	s.accept(Move{DN: users, Entry: newEntry(target)})
	testutil.Equal(t, "alice below the new name", s.content()["uid=alice,"+target] != "", true)
}

// One transaction holds the whole tree, so its size has a limit.
func TestMoveOfATooLargeTree(t *testing.T) {
	s := newDirectory(t)
	photo := strings.Repeat("x", engine.MaxEntrySize/4)
	for i := range 4 {
		s.accept(Add{Entry: newEntry(fmt.Sprintf("cn=%d,%s", i, groups), "photo", photo)})
	}
	s.refuse(TooLarge, Move{DN: groups, Entry: newEntry("ou=all," + base)})
	s.accept(Delete{DN: "cn=3," + groups}, Move{DN: groups, Entry: newEntry("ou=all," + base)})

	// A short name becomes too long together with its new parent.
	s.accept(Add{Entry: newEntry("cn=" + strings.Repeat("a", engine.MaxDNSize-100) + "," + users)})
	s.refuse(TooLarge, Move{DN: users, Entry: newEntry("ou=" + strings.Repeat("u", 200) + "," + base)})
}

// The sender repeats a request when it got no answer. It must get the first
// answer and have no second effect, also after a crash and on another server.
func TestRepeatedRequestHasOneEffect(t *testing.T) {
	s := newDirectory(t)
	add, refused := Add{Entry: user("bob")}, Delete{DN: "uid=carol," + users}
	testutil.Equal(t, "add", s.sendAs(idOf(1000), add), Accepted)
	testutil.Equal(t, "delete", s.sendAs(idOf(1001), refused), NotFound)
	s.accept(Delete{DN: "uid=bob," + users}, Add{Entry: user("carol")})

	check := func(s *server) {
		t.Helper()
		before, changes := s.content(), len(s.changes)
		testutil.Equal(t, "repeated add", s.sendAs(idOf(1000), Add{Entry: user("bob")}), Accepted)
		testutil.Equal(t, "repeated delete", s.sendAs(idOf(1001), refused), NotFound)
		testutil.Equal(t, "reported changes", len(s.changes), changes)
		if after := s.content(); !maps.Equal(before, after) {
			t.Errorf("a repeated request changed %v to %v", before, after)
		}
	}
	check(s)
	testutil.NoError(t, s.Sync())
	check(s.crash())
	other := newServer(t)
	other.takeFrom(s)
	check(other)
}

func TestOnlyTheLastResultsStay(t *testing.T) {
	s := newDirectory(t)
	s.results = newResults(3)
	testutil.NoError(t, s.results.load(s.db)) // It holds 4 results of an earlier limit.
	for i := range uint64(6) {
		testutil.Equal(t, "request", s.sendAs(idOf(100+i), Set{Name: "n", Value: []byte{byte(i)}}), Accepted)
	}
	stored := testutil.Must(s.db.Values(requestPrefix))(t)
	testutil.Equal(t, "stored results", len(stored), len(s.results.byID))
	testutil.Equal(t, "results in the order", len(s.results.requests), len(s.results.byID))
	testutil.Equal(t, "repeated last request", s.sendAs(idOf(105), Set{Name: "n"}), Accepted)
	testutil.Equal(t, "value", s.content()["set/n"], "\x05")
	testutil.Equal(t, "request that is too old", s.sendAs(idOf(100), Set{Name: "n"}), Accepted)
	testutil.Equal(t, "value", s.content()["set/n"], "")
}

// takeFrom replaces the content with that of another server.
func (s *server) takeFrom(source *server) {
	s.t.Helper()
	snapshot := testutil.Must(source.Snapshot())(s.t)
	var data bytes.Buffer
	testutil.Must(snapshot.WriteTo(&data))(s.t)
	testutil.NoError(s.t, snapshot.Close())
	received := testutil.Must(s.Receive(&data))(s.t)
	testutil.Equal(s.t, "position", received.Position(), snapshot.Position())
	replaced := s.replaced
	testutil.NoError(s.t, received.Install())
	testutil.Equal(s.t, "reports of new content", s.replaced, replaced+1)
	s.index = received.Position().Index
}

func TestSnapshotBringsPositionAndMembers(t *testing.T) {
	source := newDirectory(t)
	members := consensus.Members{{ID: 1, Addr: "one.example.com:4445"}, {ID: 2, Addr: "two.example.com:4445", Learner: true}}
	source.index++
	results, err := source.Apply([]consensus.Applied{{Position: consensus.Position{Index: source.index, Term: 7}, Members: members}})
	testutil.NoError(t, err)
	testutil.Equal(t, "result without a command", results[0], nil)

	s := newServer(t)
	position, none, err := s.State()
	testutil.NoError(t, err)
	testutil.Equal(t, "position of new data", position, consensus.Position{})
	testutil.Equal(t, "members of new data", len(none), 0)
	s.takeFrom(source)
	for _, s := range []*server{s, s.crash()} {
		position, got, err := s.State()
		testutil.NoError(t, err)
		testutil.Equal(t, "position", position, consensus.Position{Index: source.index, Term: 7})
		if !slices.Equal(got, members) {
			t.Errorf("members %v, want %v", got, members)
		}
	}

	var empty bytes.Buffer
	testutil.Must(testutil.Must(newServer(t).Snapshot())(t).WriteTo(&empty))(t)
	if _, err := s.Receive(&empty); !errors.Is(err, engine.ErrInvalidImage) {
		t.Errorf("content without a position: %v, want ErrInvalidImage", err)
	}
}

// A command that this version cannot read must stop the server before it
// counts as applied.
func TestUnknownCommandIsNoRefusal(t *testing.T) {
	s := newDirectory(t)
	before := s.content()
	_, err := s.Apply([]consensus.Applied{{Position: consensus.Position{Index: s.index + 1, Term: 1}, Command: []byte{99}}})
	if !errors.Is(err, ErrUnknownCommand) {
		t.Errorf("error %v, want ErrUnknownCommand", err)
	}
	position, _, err := s.State()
	testutil.NoError(t, err)
	testutil.Equal(t, "applied index", position.Index, s.index)
	testutil.Equal(t, "content is the same", maps.Equal(before, s.content()), true)
}

// randomOperation makes a command that often fits and often does not.
func randomOperation(random *rand.Rand) Operation {
	parents := []string{base, users, groups, "ou=a," + users, "ou=b," + groups, "ou=a,ou=b," + groups}
	dn := func() string {
		parent := parents[random.IntN(len(parents))]
		if random.IntN(3) == 0 {
			return parent
		}
		name := []string{"uid=u", "UID=U", "userid = u"}[random.IntN(3)]
		return fmt.Sprintf("%s%d,%s", name, random.IntN(8), parent)
	}
	entry := func() *storage.Entry {
		return newEntry(dn(), "uid", fmt.Sprintf("u%d", random.IntN(12)), "n", fmt.Sprint(random.IntN(1000)))
	}
	switch random.IntN(10) {
	case 0, 1, 2, 3:
		return Add{Entry: entry()}
	case 4:
		return Modify{Entry: entry()}
	case 5:
		return Delete{DN: dn()}
	case 6, 7:
		return Move{DN: dn(), Entry: entry()}
	case 8:
		return SetLogin{Key: keyOf(dn()), State: fmt.Append(nil, random.IntN(5))}
	default:
		return Set{Name: "n", Value: fmt.Append(nil, random.IntN(100))}
	}
}

// answered is a command of the log with the answer of the first server.
type answered struct {
	id        RequestID
	operation Operation
	answer    Refusal
}

// follow applies the rest of the log and compares the answers.
func (s *server) follow(log []answered) {
	s.t.Helper()
	for _, entry := range log[s.index:] {
		testutil.Equal(s.t, fmt.Sprintf("answer to %+v on the other server", entry), s.sendAs(entry.id, entry.operation), entry.answer)
	}
}

// All servers must reach the same content and give the same answers, also when
// one crashes and repeats a part of the log or gets the content of another.
func TestServersStayEqual(t *testing.T) {
	random := rand.New(rand.NewPCG(3, 4))
	steady, other := newServer(t), newServer(t)
	var log []answered
	accepted := 0
	send := func(operation Operation) {
		id := idOf(uint64(len(log) % 550)) // The last commands repeat an ID.
		log = append(log, answered{id: id, operation: operation, answer: steady.sendAs(id, operation)})
		if log[len(log)-1].answer == Accepted {
			accepted++
		}
	}
	send(Add{Entry: newEntry(base), Top: true})
	send(Add{Entry: newEntry(users)})
	send(Add{Entry: newEntry(groups)})
	for i := range 600 {
		send(randomOperation(random))
		switch {
		case i%97 == 96:
			other.follow(log)
			testutil.NoError(t, other.Sync())
		case i%97 == 50:
			other.follow(log)
			other = other.crash()
		case i%211 == 210:
			other.takeFrom(steady)
		}
	}
	other.follow(log)
	if got, want := other.content(), steady.content(); !maps.Equal(got, want) {
		t.Errorf("the servers differ:\n%v\n%v", got, want)
	}
	if accepted < 100 || accepted > 500 {
		t.Errorf("%d of %d commands were accepted, so the test proves little", accepted, len(log))
	}
}
