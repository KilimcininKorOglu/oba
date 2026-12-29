package replica

import (
	"errors"
	"testing"

	"github.com/KilimcininKorOglu/oba/internal/testutil"
)

// replyTo returns the stored reply of a request.
func (s *server) replyTo(n uint64) string {
	s.t.Helper()
	answer, known := s.results.find(idOf(n))
	testutil.Equal(s.t, "the result is known", known, true)
	return string(answer.reply)
}

// docs/cluster-design.md, Writes on Every Server: a repeated request gets the
// reply of its first attempt, also after a crash and on another server.
func TestRepeatedRequestKeepsItsReply(t *testing.T) {
	s := newDirectory(t)
	add := Answered{Operation: Add{Entry: user("bob")}, Reply: []byte("first")}
	testutil.Equal(t, "add", s.sendAs(idOf(1000), add), Accepted)
	refused := Answered{Operation: Delete{DN: "uid=carol," + users}, Reply: []byte("deleted")}
	testutil.Equal(t, "delete", s.sendAs(idOf(1001), refused), NotFound)

	check := func(s *server) {
		t.Helper()
		again := Answered{Operation: Add{Entry: user("bob")}, Reply: []byte("second")}
		testutil.Equal(t, "repeated add", s.sendAs(idOf(1000), again), Accepted)
		testutil.Equal(t, "reply", s.replyTo(1000), "first")
		testutil.Equal(t, "reply of a refused change", s.replyTo(1001), "")
	}
	check(s)
	testutil.NoError(t, s.Sync())
	check(s.crash())
	other := newServer(t)
	other.takeFrom(s)
	check(other)
}

// docs/cluster-design.md, Writes on Every Server: the replies take 16 MB together.
// The oldest go first, and their results stay.
func TestOldRepliesMakeRoom(t *testing.T) {
	s := newDirectory(t)
	const size = 6 << 20 // Two of them fit.
	for n := range uint64(4) {
		large := Answered{Operation: Set{Name: "n", Value: []byte{byte(n)}}, Reply: make([]byte, size)}
		testutil.Equal(t, "request", s.sendAs(idOf(500+n), large), Accepted)
	}
	check := func(s *server) {
		t.Helper()
		for n, want := range []int{0, 0, size, size} {
			testutil.Equal(t, "size of a reply", len(s.replyTo(500+uint64(n))), want)
		}
		testutil.Equal(t, "repeated oldest request", s.sendAs(idOf(500), Set{Name: "n"}), Accepted)
		testutil.Equal(t, "value", s.content()["set/n"], "\x03")
	}
	check(s)
	testutil.NoError(t, s.Sync())
	check(s.crash())
}

// docs/cluster-design.md, promise 3: the reply does not depend on the server.
func TestRepliesReachEveryServer(t *testing.T) {
	c := newCluster(t, 3)
	want := 0
	for id, s := range c.servers {
		want++
		reply, err := s.Submit(t.Context(), testKind, []byte("count and tell"))
		testutil.NoError(t, err)
		testutil.Equal(t, "reply on a server", string(reply), "count "+string(rune('0'+want)))

		reply, err = s.Submit(t.Context(), testKind, []byte("tell too much"))
		if !errors.Is(err, ErrReplyTooLarge) || len(reply) > 0 {
			t.Errorf("server %d: a too large reply gives %d bytes and %v, want ErrReplyTooLarge", id, len(reply), err)
		}
		testutil.Equal(t, "count after the refusal", testutil.Must(counted(c.leader().Store))(t), want)
	}
}
