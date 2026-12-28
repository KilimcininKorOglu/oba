package peer

import (
	"bytes"
	"context"
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"net"
	"sync"
	"sync/atomic"
	"time"

	"github.com/KilimcininKorOglu/oba/internal/consensus"
)

const (
	// maxFrame is larger than the largest command, which is a tree of 64 MB.
	maxFrame = 128 << 20

	// maxSilence is how long the other side can be silent before the connection
	// counts as cut. The operating system alone would notice after minutes. A
	// side that has nothing to say sends an empty frame five times in this time.
	maxSilence = 5 * time.Second
)

// timedConn gives every single read and write its own deadline. The TLS layer
// above it works in small records, so a large frame has time as long as it moves.
type timedConn struct {
	net.Conn
	limit atomic.Int64
}

func (c *timedConn) Read(p []byte) (int, error) {
	if err := c.SetReadDeadline(time.Now().Add(time.Duration(c.limit.Load()))); err != nil {
		return 0, err
	}
	return c.Conn.Read(p)
}

func (c *timedConn) Write(p []byte) (int, error) {
	if err := c.SetWriteDeadline(time.Now().Add(time.Duration(c.limit.Load()))); err != nil {
		return 0, err
	}
	return c.Conn.Write(p)
}

// conn sends and receives frames. A frame is its length and its content.
type conn struct {
	net.Conn // The TLS connection
	timed    *timedConn
	writing  sync.Mutex
	signs    time.Duration // How often this side sends an empty frame
	logger   consensus.Logger
}

func (c *conn) allowSilence(limit time.Duration) { c.timed.limit.Store(int64(limit)) }

func (c *conn) writeFrame(data []byte) error {
	if len(data) > maxFrame {
		return fmt.Errorf("peer: a message of %d bytes is too large", len(data))
	}
	header := binary.BigEndian.AppendUint32(nil, uint32(len(data))) // #nosec G115 -- at most maxFrame
	c.writing.Lock()
	defer c.writing.Unlock()
	if len(data) <= 16<<10 {
		header, data = append(header, data...), nil
	}
	if _, err := c.Write(header); err != nil {
		return err
	}
	if len(data) == 0 {
		return nil
	}
	_, err := c.Write(data)
	return err
}

// readFrame returns the next frame that is not empty.
func (c *conn) readFrame() ([]byte, error) {
	for {
		var header [4]byte
		if _, err := io.ReadFull(c, header[:]); err != nil {
			return nil, err
		}
		size := binary.BigEndian.Uint32(header[:])
		if size > maxFrame {
			return nil, fmt.Errorf("peer: a message of %d bytes is too large", size)
		}
		if size == 0 {
			continue
		}
		// The buffer grows with the data that arrives, not with what the header says.
		var data bytes.Buffer
		if _, err := io.CopyN(&data, c, int64(size)); err != nil {
			return nil, unexpected(err)
		}
		return data.Bytes(), nil
	}
}

func unexpected(err error) error {
	if errors.Is(err, io.EOF) {
		return io.ErrUnexpectedEOF
	}
	return err
}

// whileWorking runs fn and tells the other side that this one is alive.
func (c *conn) whileWorking(fn func()) {
	done := make(chan struct{})
	var signs sync.WaitGroup
	signs.Go(func() {
		ticker := time.NewTicker(c.signs)
		defer ticker.Stop()
		for {
			select {
			case <-done:
				return
			case <-ticker.C:
				if c.writeFrame(nil) != nil {
					return // The answer meets the same error.
				}
			}
		}
	})
	fn()
	close(done)
	signs.Wait()
}

// closeWith closes the connection when ctx ends. The caller calls release when it
// does not use the connection any more. It tells if the connection is still open.
func (c *conn) closeWith(ctx context.Context) (release func() bool) {
	return context.AfterFunc(ctx, c.cut)
}

// cut closes the connection without the TLS goodbye, which could block.
func (c *conn) cut() {
	if err := c.timed.Close(); err != nil && !errors.Is(err, net.ErrClosed) {
		c.logger.Warn("cluster connection not closed", "error", err)
	}
}

// Kinds of the frames that carry a database.
const (
	partData byte = iota + 1
	partEnd
)

// partWriter sends data in frames.
type partWriter struct{ c *conn }

func (w partWriter) Write(p []byte) (int, error) {
	if err := w.c.writeFrame(append([]byte{partData}, p...)); err != nil {
		return 0, err
	}
	return len(p), nil
}

// partReader reads data that a partWriter sent. It ends only at partEnd, so half
// of a database never looks complete.
type partReader struct {
	c    *conn
	rest []byte
	done bool
}

func (r *partReader) Read(p []byte) (int, error) {
	for len(r.rest) == 0 {
		if r.done {
			return 0, io.EOF
		}
		frame, err := r.c.readFrame()
		if err != nil {
			return 0, unexpected(err)
		}
		switch frame[0] {
		case partData:
			r.rest = frame[1:]
		case partEnd:
			r.done = true
		default:
			return 0, fmt.Errorf("peer: unexpected part %d", frame[0])
		}
	}
	n := copy(p, r.rest)
	r.rest = r.rest[n:]
	return n, nil
}
