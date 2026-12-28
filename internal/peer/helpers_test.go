package peer

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"os"
	"path/filepath"
	"slices"
	"sync"
	"testing"
	"time"

	"github.com/KilimcininKorOglu/oba/internal/consensus"
	"github.com/KilimcininKorOglu/oba/internal/testutil"
)

const testValidity = time.Hour

// testLog passes the events to the test and ends with it.
type testLog struct{ t *testing.T }

func (l testLog) Info(msg string, args ...any)  { l.t.Log(append([]any{msg}, args...)...) }
func (l testLog) Warn(msg string, args ...any)  { l.t.Log(append([]any{msg}, args...)...) }
func (l testLog) Error(msg string, args ...any) { l.t.Error(append([]any{msg}, args...)...) }

func newAuthority(t *testing.T) KeyPair {
	t.Helper()
	return testutil.Must(NewAuthority(testValidity))(t)
}

func write(t *testing.T, dir, name string, data []byte) string {
	t.Helper()
	path := filepath.Join(dir, name)
	testutil.NoError(t, os.WriteFile(path, data, 0o600))
	return path
}

func writeFiles(t *testing.T, ca []byte, pair KeyPair) Files {
	t.Helper()
	dir := t.TempDir()
	return Files{CA: write(t, dir, "ca.pem", ca), Cert: write(t, dir, "cert.pem", pair.Cert), Key: write(t, dir, "key.pem", pair.Key)}
}

func newCredentials(t *testing.T, authority KeyPair, node uint64) *Credentials {
	t.Helper()
	pair := testutil.Must(authority.Issue(node, testValidity))(t)
	return testutil.Must(LoadCredentials(writeFiles(t, authority.Cert, pair)))(t)
}

type got struct {
	message consensus.Message
	data    string
}

// station is a server whose node only notes what it gets.
type station struct {
	*Transport
	id     uint64
	got    chan got
	joined []uint64 // The members that had the data

	mu      sync.Mutex
	dataID  string
	removed map[uint64]bool
	refuse  error // The answer to a snapshot
}

func (s *station) Receive(m consensus.Message) { s.got <- got{message: m} }

func (s *station) ReceiveSnapshot(_ context.Context, m consensus.Message, r io.Reader) error {
	var data bytes.Buffer
	if _, err := data.ReadFrom(r); err != nil {
		return err
	}
	s.got <- got{message: m, data: data.String()}
	return s.refuse
}

func (s *station) DataID() string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.dataID
}

func (s *station) Adopt(id string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.dataID != "" {
		return errors.New("other data")
	}
	s.dataID = id
	return nil
}

func (s *station) Removed(id uint64) (bool, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.removed[id], nil
}

func (s *station) HadData(id uint64) (bool, error) { return slices.Contains(s.joined, id), nil }

func (s *station) remove(id uint64) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.removed[id] = true
}

func (s *station) member() consensus.Member { return consensus.Member{ID: s.id, Addr: s.Addr()} }

func echo(_ context.Context, from uint64, request []byte) []byte {
	return fmt.Appendf(nil, "%d: %s", from, request)
}

func newStation(t *testing.T, authority KeyPair, id uint64, dataID string, handler Handler) *station {
	t.Helper()
	s := &station{id: id, dataID: dataID, removed: map[uint64]bool{}, got: make(chan got, 100)}
	s.Transport = testutil.Must(Listen(Config{
		Address: "127.0.0.1:0", Credentials: newCredentials(t, authority, id), Membership: s, Logger: testLog{t},
	}))(t)
	s.silence = 500 * time.Millisecond
	s.Serve(s, handler)
	t.Cleanup(func() {
		if err := s.Close(); err != nil && !errors.Is(err, net.ErrClosed) {
			t.Error(err)
		}
	})
	return s
}

// wait returns the next thing that the station gets.
func (s *station) wait(t *testing.T) got {
	t.Helper()
	select {
	case g := <-s.got:
		return g
	case <-time.After(10 * time.Second):
		t.Fatalf("server %d got nothing", s.id)
		return got{}
	}
}

func (s *station) nothing(t *testing.T) {
	t.Helper()
	select {
	case g := <-s.got:
		t.Fatalf("server %d took %+v", s.id, g)
	case <-time.After(100 * time.Millisecond):
	}
}

func heartbeat(from, to, term uint64) consensus.Message {
	return consensus.Message{Kind: consensus.MsgHeartbeat, From: from, To: to, Term: term}
}
