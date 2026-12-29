package replica

import (
	"context"
	"fmt"
	"sync"
	"time"

	"github.com/KilimcininKorOglu/oba/internal/consensus"
	"github.com/KilimcininKorOglu/oba/internal/wire"
)

// askTimeout is how long a question waits for a server.
const askTimeout = 5 * time.Second

// Answerer answers a question about what only this server has, such as its logs.
// The same question can come again when its answer got lost.
type Answerer func(ctx context.Context, question []byte) ([]byte, error)

// Reply is the answer of one server.
type Reply struct {
	Node uint64
	Data []byte
	Err  error
}

// Answer sets who answers the questions of one kind. In contrast to a Service, a
// question needs no leader and changes nothing in the replicated data.
func (s *Store) Answer(kind string, answerer Answerer) {
	s.servicesMu.Lock()
	defer s.servicesMu.Unlock()
	s.answerers[kind] = answerer
}

func (s *Store) answerer(kind string) (Answerer, bool) {
	s.servicesMu.RLock()
	defer s.servicesMu.RUnlock()
	answerer, known := s.answerers[kind]
	return answerer, known
}

// Ask asks every member, this server included, and waits for all replies. The
// replies have the order of the members. A server that is no member yet asks only
// itself.
func (s *Store) Ask(ctx context.Context, kind string, question []byte) []Reply {
	status := s.Status()
	members := status.Members
	if _, exists := members.Find(status.ID); !exists {
		members = consensus.Members{{ID: status.ID}}
	}
	replies := make([]Reply, len(members))
	var wg sync.WaitGroup
	for i, member := range members {
		wg.Go(func() {
			replies[i] = Reply{Node: member.ID}
			replies[i].Data, replies[i].Err = s.ask(ctx, member, kind, question)
		})
	}
	wg.Wait()
	return replies
}

func (s *Store) ask(ctx context.Context, member consensus.Member, kind string, question []byte) ([]byte, error) {
	if member.ID == s.Status().ID {
		answerer, known := s.answerer(kind)
		if !known {
			return nil, fmt.Errorf("%w: %q", errUnknownService, kind)
		}
		return answerer(ctx, question)
	}
	if s.network == nil {
		return nil, ErrUnavailable
	}
	ctx, cancel := context.WithTimeout(ctx, askTimeout)
	defer cancel()
	message := encodeRequest(request{kind: kind, change: question})
	for {
		answer, sent, err := s.network.Request(ctx, member, message)
		switch {
		case err == nil:
			return decodeReply(answer)
		case !sent || ctx.Err() != nil:
			return nil, fmt.Errorf("%w: %w", ErrUnavailable, err)
		}
		// The connection was open and broke. After a restart of the other server all
		// connections from before are like this, and a new one works.
	}
}

// encodeReply puts the data behind the answer that every request gets.
func encodeReply(data []byte, err error) []byte {
	var w wire.Writer
	w.Bytes(encodeAnswer(outcome{}, err, nil))
	w.Bytes(data)
	return w.Data()
}

func decodeReply(reply []byte) ([]byte, error) {
	r := wire.NewReader(reply)
	answer, data := r.Bytes(), r.Bytes()
	if err := r.Done(); err != nil {
		return nil, err
	}
	if _, err := decodeAnswer(answer, nil); err != nil {
		return nil, err
	}
	return data, nil
}
