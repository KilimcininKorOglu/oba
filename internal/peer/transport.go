package peer

import (
	"context"
	"crypto/tls"
	"errors"
	"fmt"
	"io"
	"net"
	"sync"
	"time"

	"github.com/KilimcininKorOglu/oba/internal/consensus"
	"github.com/KilimcininKorOglu/oba/internal/wire"
)

const (
	protocolVersion = 1

	// openTimeout is the time for the connection, the TLS handshake and the
	// greeting together.
	openTimeout = 5 * time.Second

	// maxGreeting is the number of incoming connections that can be in the
	// handshake at the same time. A client without a certificate gets no further.
	maxGreeting = 1024
)

// ErrRefused means that another server does not accept this one.
var ErrRefused = errors.New("peer: the other server refuses")

// purpose says what a connection carries.
type purpose byte

const (
	forSigns purpose = iota + 1
	forEntries
	forData
	forRequests
)

// Receiver takes what the other nodes send. It is a consensus.Node.
type Receiver interface {
	Receive(m consensus.Message)
	ReceiveSnapshot(ctx context.Context, m consensus.Message, r io.Reader) error
}

// Handler answers a request of another server.
type Handler func(ctx context.Context, from uint64, request []byte) []byte

// Membership tells which servers belong together.
type Membership interface {
	// DataID names the data of this server. It is empty before a new server has
	// any.
	DataID() string

	// Adopt makes the data of another server the data of this one. It fails when
	// this server has other data. A restored server has a new data ID, so the
	// servers with the old data cannot mix with it.
	Adopt(dataID string) error

	// Removed tells if the server was removed from the cluster. A server that is
	// unknown is not refused: this one can be behind and not know it yet.
	Removed(id uint64) (bool, error)

	// HadData tells if the server is a member that had the data. When it comes
	// without data, it forgot what it confirmed, and its vote is worth nothing.
	HadData(id uint64) (bool, error)
}

// Config describes a Transport.
type Config struct {
	Address     string
	Credentials *Credentials
	Membership  Membership
	Logger      consensus.Logger
}

// Transport connects this server with the others. It implements
// consensus.Transport.
type Transport struct {
	config   Config
	listener net.Listener
	greeting chan struct{}
	silence  time.Duration

	ctx    context.Context
	cancel context.CancelFunc
	wg     sync.WaitGroup

	serving  chan struct{} // Closed by Serve, which sets the next two fields
	receiver Receiver
	handler  Handler

	mu    sync.Mutex
	links map[uint64]*link
}

// Listen opens the cluster port. The transport takes nothing before Serve.
func Listen(config Config) (*Transport, error) {
	listener, err := net.Listen("tcp", config.Address)
	if err != nil {
		return nil, fmt.Errorf("open the cluster port: %w", err)
	}
	t := &Transport{
		config:   config,
		listener: listener,
		greeting: make(chan struct{}, maxGreeting),
		silence:  maxSilence,
		serving:  make(chan struct{}),
		links:    make(map[uint64]*link),
	}
	t.ctx, t.cancel = context.WithCancel(context.Background())
	return t, nil
}

// Addr returns the address of the cluster port.
func (t *Transport) Addr() string { return t.listener.Addr().String() }

// Serve starts to take connections.
func (t *Transport) Serve(receiver Receiver, handler Handler) {
	t.receiver, t.handler = receiver, handler
	close(t.serving)
	t.wg.Go(t.accept)
}

// Close closes the port and all connections and waits for their goroutines.
func (t *Transport) Close() error {
	t.cancel()
	err := t.listener.Close()
	t.mu.Lock()
	for _, link := range t.links {
		for _, idle := range link.idle {
			idle.cut()
		}
		link.idle = nil
	}
	t.mu.Unlock()
	t.wg.Wait()
	return err
}

func (t *Transport) accept() {
	for {
		raw, err := t.listener.Accept()
		if t.ctx.Err() != nil {
			return
		}
		if err != nil {
			t.config.Logger.Warn("cluster port takes no connection", "error", err)
			t.pause(100 * time.Millisecond)
			continue
		}
		select {
		case t.greeting <- struct{}{}:
			t.wg.Go(func() { t.take(raw) })
		case <-t.ctx.Done():
			return
		}
	}
}

func (t *Transport) pause(d time.Duration) {
	select {
	case <-time.After(d):
	case <-t.ctx.Done():
	}
}

// take greets an incoming connection and serves it until it ends.
func (t *Transport) take(raw net.Conn) {
	c, from, use, err := t.welcome(raw)
	<-t.greeting
	if err != nil {
		t.config.Logger.Warn("cluster connection refused", "from", raw.RemoteAddr().String(), "error", err)
		if err := raw.Close(); err != nil && !errors.Is(err, net.ErrClosed) {
			t.config.Logger.Warn("refused cluster connection not closed", "error", err)
		}
		return
	}
	defer c.cut()
	defer c.closeWith(t.ctx)()
	switch use {
	case forSigns, forEntries:
		t.carry(c, from, use)
	case forData:
		err = t.takeData(c, from)
	case forRequests:
		err = t.answer(c, from)
	}
	if err != nil && t.ctx.Err() == nil {
		t.config.Logger.Warn("cluster connection failed", "member", from, "error", err)
	}
}

func (t *Transport) wrap(raw net.Conn, over func(net.Conn) *tls.Conn) (*conn, *tls.Conn) {
	timed := &timedConn{Conn: raw}
	timed.limit.Store(int64(t.silence))
	secure := over(timed)
	return &conn{Conn: secure, timed: timed, signs: t.silence / 5, logger: t.config.Logger}, secure
}

// welcome checks who connects, for what, and if both have the same data.
func (t *Transport) welcome(raw net.Conn) (*conn, uint64, purpose, error) {
	ctx, cancel := context.WithTimeout(t.ctx, openTimeout)
	defer cancel()
	c, secure := t.wrap(raw, func(n net.Conn) *tls.Conn { return tls.Server(n, t.config.Credentials.server()) })
	defer c.closeWith(ctx)()

	if err := secure.HandshakeContext(ctx); err != nil {
		return nil, 0, 0, err
	}
	from, err := t.config.Credentials.remote(secure.ConnectionState())
	if err != nil {
		return nil, 0, 0, err
	}
	hello, err := c.readFrame()
	if err != nil {
		return nil, 0, 0, err
	}
	use, dataID, err := t.checkHello(from, hello)
	refusal := ""
	if err != nil {
		refusal = err.Error()
	}
	var w wire.Writer
	w.String(refusal)
	w.String(t.config.Membership.DataID())
	if err := errors.Join(err, c.writeFrame(w.Data())); err != nil {
		return nil, 0, 0, err
	}
	// The other side can refuse this server after the reply. Only its last word
	// makes its data the data of a new server.
	if _, err := c.readFrame(); err != nil {
		return nil, 0, 0, fmt.Errorf("the other server refuses: %w", err)
	}
	return c, from, use, t.agree(from, dataID)
}

func (t *Transport) checkHello(from uint64, hello []byte) (purpose, string, error) {
	r := wire.NewReader(hello)
	version, use, dataID := r.Byte(), purpose(r.Byte()), r.String()
	switch {
	case version != protocolVersion:
		return 0, "", fmt.Errorf("peer: server %d speaks version %d of the cluster protocol, this server speaks %d", from, version, protocolVersion)
	case r.Done() != nil || use < forSigns || use > forRequests:
		return 0, "", wire.ErrMalformed
	}
	err := t.checkMember(from)
	if t.config.Membership.DataID() != "" {
		err = errors.Join(err, t.agree(from, dataID))
	}
	return use, dataID, err
}

func (t *Transport) checkMember(id uint64) error {
	removed, err := t.config.Membership.Removed(id)
	if removed {
		return fmt.Errorf("peer: server %d was removed from the cluster", id)
	}
	return err
}

// agree checks that this server and the server id have the same data. A new
// server has none yet.
func (t *Transport) agree(id uint64, dataID string) error {
	if dataID == t.config.Membership.DataID() {
		return nil
	}
	if dataID != "" {
		return t.config.Membership.Adopt(dataID)
	}
	had, err := t.config.Membership.HadData(id)
	if had {
		return fmt.Errorf("peer: server %d lost its data: remove it from the cluster, empty its data directory and add it again", id)
	}
	return err
}

// open connects to another server.
func (t *Transport) open(ctx context.Context, to consensus.Member, use purpose) (*conn, error) {
	ctx, cancel := context.WithTimeout(ctx, openTimeout)
	defer cancel()
	var dialer net.Dialer
	raw, err := dialer.DialContext(ctx, "tcp", to.Addr)
	if err != nil {
		return nil, err
	}
	c, secure := t.wrap(raw, func(n net.Conn) *tls.Conn { return tls.Client(n, t.config.Credentials.client(to.ID)) })
	release := c.closeWith(ctx)
	if err := t.introduce(ctx, c, secure, to.ID, use); err != nil {
		c.cut()
		return nil, err
	}
	if !release() {
		return nil, ctx.Err()
	}
	return c, nil
}

func (t *Transport) introduce(ctx context.Context, c *conn, secure *tls.Conn, id uint64, use purpose) error {
	if err := secure.HandshakeContext(ctx); err != nil {
		return err
	}
	var w wire.Writer
	w.Byte(protocolVersion)
	w.Byte(byte(use))
	w.String(t.config.Membership.DataID())
	if err := c.writeFrame(w.Data()); err != nil {
		return err
	}
	reply, err := c.readFrame()
	if err != nil {
		return err
	}
	r := wire.NewReader(reply)
	refusal, dataID := r.String(), r.String()
	if err := r.Done(); err != nil {
		return err
	}
	if refusal != "" {
		return fmt.Errorf("%w: %s", ErrRefused, refusal)
	}
	if err := t.agree(id, dataID); err != nil {
		return err
	}
	return c.writeFrame([]byte{1})
}
