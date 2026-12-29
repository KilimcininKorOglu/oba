package replica

import (
	"context"
	"errors"
	"io"
	"maps"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/KilimcininKorOglu/oba/internal/consensus"
	"github.com/KilimcininKorOglu/oba/internal/storage/engine"
	"github.com/KilimcininKorOglu/oba/internal/testutil"
)

// alone is the network of a server without other servers.
type alone struct{ t *testing.T }

func (a alone) Send(to consensus.Member, _ consensus.Message) {
	a.t.Errorf("message to member %d of a single server", to.ID)
}

func (a alone) SendSnapshot(context.Context, consensus.Member, consensus.Message, io.WriterTo) error {
	return errors.New("a single server sends no data")
}

type nodeLog struct{ t *testing.T }

func (l nodeLog) Info(msg string, args ...any)  { l.t.Log(append([]any{msg}, args...)...) }
func (l nodeLog) Warn(msg string, args ...any)  { l.t.Log(append([]any{msg}, args...)...) }
func (l nodeLog) Error(msg string, args ...any) { l.t.Error(append([]any{msg}, args...)...) }

// run starts a node on the server and waits until it takes commands.
func (s *server) run() *consensus.Node {
	s.t.Helper()
	node := testutil.Must(consensus.Start(consensus.Config{
		ID:               1,
		LogPath:          filepath.Join(s.dir, "consensus.log"),
		Machine:          s.Machine,
		Transport:        alone{s.t},
		Logger:           nodeLog{s.t},
		Bootstrap:        consensus.Members{{ID: 1, Addr: "one.example.com:4445"}},
		Heartbeat:        5 * time.Millisecond,
		SnapshotInterval: 5,
	}))(s.t)
	s.t.Cleanup(func() { testutil.NoError(s.t, node.Stop()) })
	for deadline := time.Now().Add(10 * time.Second); !node.Status().Ready; time.Sleep(time.Millisecond) {
		if time.Now().After(deadline) {
			s.t.Fatal("the node takes no commands")
		}
	}
	return node
}

// A single server orders its writes with the same log as a cluster. After a
// crash the log brings back what the database did not have on the disk.
func TestMachineBehindANode(t *testing.T) {
	s := newServer(t)
	node := s.run()
	sent := uint64(0)
	propose := func(want Refusal, operation Operation) {
		t.Helper()
		sent++
		command := Command{ID: idOf(sent), Operation: operation}
		result, _, err := node.Propose(t.Context(), node.Status().Term, command.Encode())
		testutil.NoError(t, err)
		testutil.Equal(t, "answer", result, any(want))
	}
	restart := func() {
		t.Helper()
		before := s.content()
		testutil.NoError(t, node.Stop())
		s = s.crash()
		node = s.run()
		if after := s.content(); !maps.Equal(before, after) {
			t.Errorf("the restart changed %d entries and values to %d", len(before), len(after))
		}
	}

	propose(Accepted, Add{Entry: newEntry(base), Top: true})
	propose(Accepted, Add{Entry: newEntry(users)})
	propose(NoParent, Add{Entry: newEntry("cn=a," + groups)})
	restart()
	for _, name := range []string{"a", "b", "c", "d", "e", "f", "g", "h", "i", "j", "k", "l"} {
		propose(Accepted, Add{Entry: user(name)})
	}
	propose(Accepted, Move{DN: users, Entry: newEntry("ou=people," + base)})
	propose(Accepted, SetLogin{Key: "uid=a,ou=people," + base, State: []byte("1")})
	propose(HasChildren, Delete{DN: "ou=people," + base})
	restart()

	// The largest entry that is allowed must also pass the log.
	photo := newEntry("cn=photo,"+base, "photo", strings.Repeat("x", engine.MaxEntrySize-1024))
	propose(Accepted, Add{Entry: photo})
	propose(Accepted, Set{Name: "acl", Value: []byte("rules")})
	restart()
	testutil.Equal(t, "value", s.content()["set/acl"], "rules")
}
