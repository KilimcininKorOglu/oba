package peer

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"reflect"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/KilimcininKorOglu/oba/internal/consensus"
	"github.com/KilimcininKorOglu/oba/internal/testutil"
)

func ask(from, to *station, request string) (string, error) {
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	answer, _, err := from.Request(ctx, to.member(), []byte(request))
	return string(answer), err
}

func pair(t *testing.T, handler Handler) (first, second *station) {
	t.Helper()
	authority := newAuthority(t)
	return newStation(t, authority, 1, testData, handler), newStation(t, authority, 2, testData, handler)
}

func TestMessagesReachTheOtherNode(t *testing.T) {
	first, second := pair(t, echo)
	want := fullMessage()
	first.Send(second.member(), want)
	if got := second.wait(t).message; !reflect.DeepEqual(got, want) {
		t.Errorf("message = %+v, want %+v", got, want)
	}
	// A new server does not know the address of the leader, but it answers.
	second.Send(consensus.Member{ID: 1}, consensus.Message{Kind: consensus.MsgAppendReply, From: 2, To: 1})
	first.Send(second.member(), heartbeat(1, 2, 1))
	second.wait(t)
	testutil.Equal(t, "answer", first.wait(t).message.Kind, consensus.MsgAppendReply)
}

func TestSendNeverBlocks(t *testing.T) {
	first, _ := pair(t, echo)
	done := make(chan struct{})
	go func() {
		defer close(done)
		for range 10 * queueLength {
			first.Send(consensus.Member{ID: 5, Addr: "127.0.0.1:1"}, heartbeat(1, 5, 1))
		}
	}()
	select {
	case <-done:
	case <-time.After(5 * time.Second):
		t.Fatal("Send waits for a server that is not there")
	}
}

// proxy stands for the network between two servers.
type proxy struct {
	net.Listener
	target string
	cut    atomic.Bool // The network swallows everything and says nothing.
	wg     sync.WaitGroup
	mu     sync.Mutex
	open   []net.Conn
}

func newProxy(t *testing.T, target string) *proxy {
	t.Helper()
	p := &proxy{Listener: testutil.Must(net.Listen("tcp", "127.0.0.1:0"))(t), target: target}
	p.wg.Go(p.run)
	t.Cleanup(func() {
		testutil.Close(t, p.Listener)
		p.mu.Lock()
		for _, c := range p.open {
			if err := c.Close(); err != nil && !errors.Is(err, net.ErrClosed) {
				t.Error(err)
			}
		}
		p.mu.Unlock()
		p.wg.Wait()
	})
	return p
}

func (p *proxy) run() {
	for {
		in, err := p.Accept()
		if err != nil {
			return
		}
		out, err := net.Dial("tcp", p.target)
		p.mu.Lock()
		p.open = append(p.open, in)
		if err == nil {
			p.open = append(p.open, out)
			p.wg.Go(func() { p.copy(out, in) })
			p.wg.Go(func() { p.copy(in, out) })
		}
		p.mu.Unlock()
	}
}

func (p *proxy) copy(to, from net.Conn) {
	buffer := make([]byte, 32<<10)
	for {
		n, err := from.Read(buffer)
		if err != nil {
			return
		}
		if p.cut.Load() {
			continue
		}
		if _, err := to.Write(buffer[:n]); err != nil {
			return
		}
	}
}

// A cut network says nothing. Both sides must notice it alone, and messages flow
// again soon after the network is back.
func TestCutNetworkIsNoticed(t *testing.T) {
	first, second := pair(t, echo)
	network := newProxy(t, second.Addr())
	to := consensus.Member{ID: 2, Addr: network.Addr().String()}
	first.Send(to, heartbeat(1, 2, 1))
	second.wait(t)

	network.cut.Store(true)
	time.Sleep(3 * first.silence)
	for _, s := range []*station{first, second} {
		s.Transport.mu.Lock()
		open := s.link(3 - s.id).signs.open
		s.Transport.mu.Unlock()
		testutil.Equal(t, fmt.Sprintf("connections of server %d", s.id), open, 0)
	}

	network.cut.Store(false)
	deadline := time.Now().Add(10 * time.Second)
	for len(second.got) == 0 && time.Now().Before(deadline) {
		first.Send(to, heartbeat(1, 2, 2))
		time.Sleep(20 * time.Millisecond)
	}
	testutil.Equal(t, "term", second.wait(t).message.Term, 2)
}

// A silent connection stays open, because both sides send signs of life.
func TestSilentConnectionStaysOpen(t *testing.T) {
	first, second := pair(t, echo)
	first.Send(second.member(), heartbeat(1, 2, 1))
	second.wait(t)
	time.Sleep(3 * first.silence)
	// Without an address only the open connection can carry it.
	second.Send(consensus.Member{ID: 1}, heartbeat(2, 1, 3))
	testutil.Equal(t, "term", first.wait(t).message.Term, 3)
}

type text string

func (d text) WriteTo(w io.Writer) (int64, error) { return io.Copy(w, strings.NewReader(string(d))) }

// broken ends in the middle.
type broken struct{ text }

func (d broken) WriteTo(w io.Writer) (int64, error) {
	n, err := d.text.WriteTo(w)
	return n, errors.Join(err, errors.New("disk failure"))
}

func TestWholeDataReachesTheOtherNode(t *testing.T) {
	first, second := pair(t, echo)
	m := consensus.Message{Kind: consensus.MsgSnapshot, From: 1, To: 2, Term: 3, Prev: consensus.Position{Index: 5, Term: 2}}
	large := text(strings.Repeat("0123456789", 100_000))
	for _, data := range []text{large, ""} {
		testutil.NoError(t, first.SendSnapshot(context.Background(), second.member(), m, data))
		got := second.wait(t)
		if got.data != string(data) || !reflect.DeepEqual(got.message, m) {
			t.Errorf("got %d bytes with %+v, want %d with %+v", len(got.data), got.message, len(data), m)
		}
	}

	if err := first.SendSnapshot(context.Background(), second.member(), m, broken{large}); err == nil {
		t.Error("half of the data counts as sent")
	}
	second.nothing(t)

	second.refuse = errors.New("no space")
	err := first.SendSnapshot(context.Background(), second.member(), m, large)
	if err == nil || !strings.Contains(err.Error(), "no space") {
		t.Errorf("SendSnapshot() = %v, want the reason of the other node", err)
	}
}

func TestRequestsGetTheirOwnAnswers(t *testing.T) {
	first, second := pair(t, echo)
	var wg sync.WaitGroup
	for i := range 40 {
		wg.Go(func() {
			request := fmt.Sprintf("request %d", i)
			answer, err := ask(first, second, request)
			if err != nil || answer != "1: "+request {
				t.Errorf("answer to %q = %q, %v", request, answer, err)
			}
		})
	}
	wg.Wait()
}

// The other server can need more time than the longest silence.
func TestSlowAnswerArrives(t *testing.T) {
	first, second := pair(t, func(_ context.Context, _ uint64, request []byte) []byte {
		time.Sleep(3 * 500 * time.Millisecond)
		return request
	})
	testutil.Equal(t, "answer", testutil.Must(ask(first, second, "slow"))(t), "slow")
}

// The caller must know if a failed request can have had an effect.
func TestFailedRequestTellsIfItWasSent(t *testing.T) {
	block := make(chan struct{})
	first, second := pair(t, func(ctx context.Context, _ uint64, _ []byte) []byte {
		close(block)
		<-ctx.Done()
		return nil
	})
	_, sent, err := first.Request(context.Background(), consensus.Member{ID: 2, Addr: "127.0.0.1:1"}, []byte("x"))
	if err == nil || sent {
		t.Errorf("nobody listens: sent = %v, error = %v", sent, err)
	}

	ctx, cancel := context.WithCancel(context.Background())
	go func() {
		<-block
		cancel()
	}()
	_, sent, err = first.Request(ctx, second.member(), []byte("x"))
	if !errors.Is(err, context.Canceled) || !sent {
		t.Errorf("the caller gave up: sent = %v, error = %v", sent, err)
	}
}

// Close must end every connection, also those that wait for a next request.
func TestCloseEndsEverything(t *testing.T) {
	first, second := pair(t, echo)
	testutil.Must(ask(first, second, "x"))(t)
	first.Send(second.member(), heartbeat(1, 2, 1))
	second.wait(t)
	done := make(chan error, 2)
	go func() { done <- first.Close() }()
	go func() { done <- second.Close() }()
	for range 2 {
		select {
		case err := <-done:
			testutil.NoError(t, err)
		case <-time.After(5 * time.Second):
			t.Fatal("Close waits")
		}
	}
	if _, err := ask(first, second, "x"); err == nil {
		t.Error("a closed transport sends requests")
	}
}
