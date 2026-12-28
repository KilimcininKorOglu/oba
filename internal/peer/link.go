package peer

import (
	"context"
	"errors"
	"fmt"
	"sync"
	"time"

	"github.com/KilimcininKorOglu/oba/internal/consensus"
)

const (
	// queueLength is more than the messages that a leader sends without an answer.
	queueLength = 256

	// redialPause is the pause after a failed connection. A server that refused
	// this one gets more time, because it will hardly change its mind.
	redialPause  = 500 * time.Millisecond
	refusedPause = 10 * time.Second
)

// lane carries the messages of one purpose to one server. All connections for it
// take their messages from the same queue, so an answer finds its way also when
// only the other server knows the address of this one.
type lane struct {
	queue   chan consensus.Message
	open    int  // Connections that take from the queue
	dialing bool // A goroutine opens a connection.
}

// link is what this server has to one other server.
type link struct {
	signs, entries lane
	idle           []idleConn // Connections for requests that wait for the next one
	failing        bool       // The last connection failed, and the log says so.
}

func (l *link) lane(use purpose) *lane {
	if use == forEntries {
		return &l.entries
	}
	return &l.signs
}

// link returns the link to a server. The caller holds the lock.
func (t *Transport) link(id uint64) *link {
	l := t.links[id]
	if l == nil {
		l = &link{
			signs:   lane{queue: make(chan consensus.Message, queueLength)},
			entries: lane{queue: make(chan consensus.Message, queueLength)},
		}
		t.links[id] = l
	}
	return l
}

// Send sends a message, or drops it when the queue is full. The node repeats what
// got lost.
func (t *Transport) Send(to consensus.Member, m consensus.Message) {
	use := forSigns
	if m.Kind == consensus.MsgAppend {
		use = forEntries
	}
	t.mu.Lock()
	defer t.mu.Unlock()
	lane := t.link(to.ID).lane(use)
	select {
	case lane.queue <- m:
	default:
	}
	if lane.open == 0 && !lane.dialing && to.Addr != "" && t.ctx.Err() == nil {
		lane.dialing = true
		t.wg.Go(func() { t.dial(to, use) })
	}
}

// dial opens a connection for a lane and uses it until it ends.
func (t *Transport) dial(to consensus.Member, use purpose) {
	select {
	case <-t.serving:
	case <-t.ctx.Done():
		return
	}
	c, err := t.open(t.ctx, to, use)
	t.report(to, err)
	switch {
	case errors.Is(err, ErrRefused):
		t.pause(refusedPause)
	case err != nil:
		t.pause(redialPause)
	}
	t.mu.Lock()
	lane := t.link(to.ID).lane(use)
	lane.dialing = false
	if err != nil {
		for range len(lane.queue) { // They are too old to be useful.
			<-lane.queue
		}
	}
	t.mu.Unlock()
	if err == nil {
		defer c.cut()
		defer c.closeWith(t.ctx)()
		t.carry(c, to.ID, use)
	}
}

// report logs when a server cannot be reached and when it can again.
func (t *Transport) report(to consensus.Member, err error) {
	t.mu.Lock()
	link := t.link(to.ID)
	changed := link.failing != (err != nil)
	link.failing = err != nil
	t.mu.Unlock()
	switch {
	case !changed || t.ctx.Err() != nil:
	case err != nil:
		t.config.Logger.Warn("cluster member cannot be reached", "member", to.ID, "address", to.Addr, "error", err)
	default:
		t.config.Logger.Info("cluster member can be reached again", "member", to.ID)
	}
}

// carry exchanges messages over a connection until it ends.
func (t *Transport) carry(c *conn, with uint64, use purpose) {
	t.mu.Lock()
	lane := t.link(with).lane(use)
	lane.open++
	t.mu.Unlock()

	ctx, cancel := context.WithCancel(t.ctx)
	var writer sync.WaitGroup
	writer.Go(func() {
		defer c.cut() // It ends the reader too.
		c.drain(ctx, lane.queue)
	})
	err := t.receive(c, with)
	cancel()
	writer.Wait()

	t.mu.Lock()
	lane.open--
	t.mu.Unlock()
	if t.ctx.Err() == nil {
		t.config.Logger.Info("cluster connection ended", "member", with, "reason", err)
	}
}

// drain writes the messages of the queue, and an empty frame in a silent second.
func (c *conn) drain(ctx context.Context, queue <-chan consensus.Message) {
	ticker := time.NewTicker(c.signs)
	defer ticker.Stop()
	for {
		var frame []byte
		select {
		case <-ctx.Done():
			return
		case m := <-queue:
			frame = encodeMessage(m)
		case <-ticker.C:
		}
		if c.writeFrame(frame) != nil {
			return
		}
	}
}

// receive hands the messages of a connection to the node.
func (t *Transport) receive(c *conn, from uint64) error {
	for {
		m, err := t.readMessage(c, from)
		if err != nil {
			return err
		}
		t.receiver.Receive(m)
	}
}

// readMessage reads a message and checks that it is from the server at the other
// end. A server that was removed meanwhile is refused.
func (t *Transport) readMessage(c *conn, from uint64) (consensus.Message, error) {
	frame, err := c.readFrame()
	if err != nil {
		return consensus.Message{}, err
	}
	m, err := decodeMessage(frame)
	switch {
	case err != nil:
		return m, err
	case m.From != from || m.To != t.config.Credentials.Node:
		return m, fmt.Errorf("peer: server %d sent a message from %d to %d", from, m.From, m.To)
	case t.config.Membership.Removed(from):
		return m, fmt.Errorf("peer: server %d was removed from the cluster", from)
	}
	return m, nil
}
