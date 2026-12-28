package peer

import (
	"bufio"
	"context"
	"errors"
	"fmt"
	"io"
	"time"

	"github.com/KilimcininKorOglu/oba/internal/consensus"
)

const (
	// The side that sends a request drops an idle connection before the other
	// side does, so that a request does not meet a closed one.
	idleLimit       = 30 * time.Second
	answerIdleLimit = 60 * time.Second

	maxIdle = 16

	// dataSilence is longer than silence, because the other server writes the
	// data to its disk while it reads.
	dataSilence = time.Minute

	partSize = 256 << 10
)

type idleConn struct {
	*conn
	since time.Time
}

// Request sends a request to another server and returns its answer. When it
// fails, sent tells if the other server can have got the request.
func (t *Transport) Request(ctx context.Context, to consensus.Member, request []byte) (answer []byte, sent bool, err error) {
	c := t.takeIdle(to.ID)
	if c == nil {
		if c, err = t.open(ctx, to, forRequests); err != nil {
			return nil, false, err
		}
	}
	release := c.closeWith(ctx)
	closing := c.closeWith(t.ctx)
	if err = c.writeFrame(request); err == nil {
		answer, err = c.readFrame()
	}
	usable := release()
	if usable = closing() && usable; err == nil && usable {
		t.keepIdle(to.ID, c)
		return answer, true, nil
	}
	c.cut()
	if err != nil {
		return nil, true, errors.Join(err, ctx.Err())
	}
	return answer, true, nil
}

func (t *Transport) takeIdle(id uint64) *conn {
	t.mu.Lock()
	defer t.mu.Unlock()
	link := t.link(id)
	for n := len(link.idle); n > 0; n = len(link.idle) {
		last := link.idle[n-1]
		link.idle = link.idle[:n-1]
		if time.Since(last.since) < idleLimit {
			return last.conn
		}
		last.cut()
	}
	return nil
}

func (t *Transport) keepIdle(id uint64, c *conn) {
	t.mu.Lock()
	defer t.mu.Unlock()
	link := t.link(id)
	if len(link.idle) == maxIdle || t.ctx.Err() != nil {
		c.cut()
		return
	}
	link.idle = append(link.idle, idleConn{conn: c, since: time.Now()})
}

// answer serves the requests of a connection one after the other.
func (t *Transport) answer(c *conn, from uint64) error {
	for {
		c.allowSilence(answerIdleLimit)
		request, err := c.readFrame()
		if err != nil {
			return nil // The other side closes an idle connection like this.
		}
		if t.config.Membership.Removed(from) {
			return fmt.Errorf("peer: server %d was removed from the cluster", from)
		}
		c.allowSilence(t.silence)
		var answer []byte
		c.whileWorking(func() { answer = t.handler(t.ctx, from, request) })
		if err := c.writeFrame(answer); err != nil {
			return err
		}
	}
}

// SendSnapshot sends the whole data and waits until the other node uses it.
func (t *Transport) SendSnapshot(ctx context.Context, to consensus.Member, m consensus.Message, data io.WriterTo) error {
	select {
	case <-t.serving:
	case <-ctx.Done():
		return ctx.Err()
	}
	c, err := t.open(ctx, to, forData)
	if err != nil {
		return err
	}
	defer c.cut()
	defer c.closeWith(ctx)()
	c.allowSilence(dataSilence)

	if err := c.writeFrame(encodeMessage(m)); err != nil {
		return err
	}
	parts := bufio.NewWriterSize(partWriter{c}, partSize)
	if _, err := data.WriteTo(parts); err != nil {
		return err
	}
	if err := errors.Join(parts.Flush(), c.writeFrame([]byte{partEnd})); err != nil {
		return err
	}
	result, err := c.readFrame()
	if err != nil {
		return err
	}
	if refusal := string(result[1:]); refusal != "" {
		return errors.New(refusal)
	}
	return nil
}

// takeData hands the data of another node to this one.
func (t *Transport) takeData(c *conn, from uint64) error {
	c.allowSilence(dataSilence)
	m, err := t.readMessage(c, from)
	if err != nil {
		return err
	}
	// The first byte keeps the answer from being an empty frame.
	result := []byte{partEnd}
	c.whileWorking(func() { err = t.receiver.ReceiveSnapshot(t.ctx, m, &partReader{c: c}) })
	if err != nil {
		result = append(result, err.Error()...)
	}
	return errors.Join(err, c.writeFrame(result))
}
