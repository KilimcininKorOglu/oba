package replica

import (
	"context"
	"errors"
	"fmt"
	"testing"

	"github.com/KilimcininKorOglu/oba/internal/consensus"
	"github.com/KilimcininKorOglu/oba/internal/testutil"
)

const nameKind = "name"

func answerWithName(s *clusterServer) {
	id := s.Status().ID
	s.Answer(nameKind, func(_ context.Context, question []byte) ([]byte, error) {
		if string(question) == "fail" {
			return nil, fmt.Errorf("server %d fails", id)
		}
		return fmt.Appendf(nil, "%s%d", question, id), nil
	})
}

// Each server answers for itself, also one that does not lead, and also when no
// server leads.
func TestEachServerAnswersForItself(t *testing.T) {
	c := newCluster(t, 3)
	for _, s := range c.servers {
		answerWithName(s)
	}
	c.leader()
	for id, s := range c.servers {
		for _, question := range []string{"n", "fail"} {
			for i, reply := range s.Ask(t.Context(), nameKind, []byte(question)) {
				want, failure := fmt.Sprintf("n%d", i+1), "<nil>"
				if question == "fail" {
					want, failure = "", fmt.Sprintf("server %d fails", i+1)
				}
				name := fmt.Sprintf("reply %d to server %d", i, id)
				testutil.Equal(t, name+": node", reply.Node, uint64(i)+1)
				testutil.Equal(t, name, string(reply.Data), want)
				testutil.Equal(t, name+": error", fmt.Sprint(reply.Err), failure)
			}
		}
	}

	c.servers[1].stop()
	c.servers[2].stop()
	replies := c.servers[3].Ask(t.Context(), nameKind, []byte("n"))
	testutil.Equal(t, "replies", len(replies), 3)
	for _, reply := range replies[:2] {
		if !errors.Is(reply.Err, ErrUnavailable) {
			t.Errorf("reply of the stopped server %d: %v, want %v", reply.Node, reply.Err, ErrUnavailable)
		}
	}
	testutil.Equal(t, "own reply", string(replies[2].Data), "n3")
}

// The connections from before a restart are broken. The first question must not
// fail because of them.
func TestRestartedServerAnswersTheFirstQuestion(t *testing.T) {
	c := newCluster(t, 3)
	for _, s := range c.servers {
		answerWithName(s)
	}
	c.leader()
	testutil.NoError(t, c.servers[1].Ask(t.Context(), nameKind, []byte("n"))[1].Err)
	old := c.servers[2]
	old.stop()
	answerWithName(c.start(c.first[1], old.dir, false))
	reply := c.servers[1].Ask(t.Context(), nameKind, []byte("n"))[1]
	testutil.NoError(t, reply.Err)
	testutil.Equal(t, "reply after the restart", string(reply.Data), "n2")
}

func TestServerWithoutAClusterAsksItself(t *testing.T) {
	c := newCluster(t, 1)
	waiting := c.start(consensus.Member{ID: 2, Addr: freeAddress(t)}, t.TempDir(), true)
	answerWithName(waiting)
	replies := waiting.Ask(t.Context(), nameKind, []byte("n"))
	testutil.Equal(t, "replies", len(replies), 1)
	testutil.Equal(t, "own reply", string(replies[0].Data), "n2")
}
