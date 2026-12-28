package raft

import (
	"context"
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"net"
	"sync"
	"time"

	"github.com/KilimcininKorOglu/oba/internal/fsutil"
)

const (
	// messageHeaderSize is [type:1][length:4].
	messageHeaderSize = 5

	// maxMessageSize limits one RPC message, so that a peer cannot make the
	// node allocate unlimited memory.
	maxMessageSize = 64 * 1024 * 1024

	// maxBatchEntries and maxBatchSize limit one AppendEntries message.
	maxBatchEntries = 1000
	maxBatchSize    = 16 * 1024 * 1024
)

// Transport defines the interface for Raft RPC communication.
type Transport interface {
	// Send sends an RPC to a peer and waits for response.
	Send(peerID uint64, msgType uint8, data []byte) ([]byte, error)

	// SendAlone is like Send, but a slow answer does not hold up other calls of
	// Send to the same peer.
	SendAlone(peerID uint64, msgType uint8, data []byte) ([]byte, error)

	// Listen starts listening for incoming RPCs.
	Listen(handler RPCHandler) error

	// Close shuts down the transport.
	Close() error

	// LocalAddr returns the local address.
	LocalAddr() string
}

// RPCHandler handles incoming RPC messages.
// Returns the response data to send back.
type RPCHandler func(msgType uint8, data []byte) []byte

// TCPTransport implements Transport using TCP.
type TCPTransport struct {
	addr     string
	listener net.Listener
	peers    map[uint64]string      // peerID -> address
	conns    map[uint64]net.Conn    // peerID -> connection
	connMu   map[uint64]*sync.Mutex // peerID -> connection mutex
	handler  RPCHandler
	logger   Logger
	timeout  time.Duration
	closed   bool
	mu       sync.RWMutex
	wg       sync.WaitGroup

	// dialing ends when the transport closes, so that a peer that does not
	// answer cannot hold up the stop of the node.
	dialing     context.Context
	stopDialing context.CancelFunc
}

// NewTCPTransport creates a new TCP transport.
func NewTCPTransport(addr string, peers map[uint64]string) *TCPTransport {
	dialing, stopDialing := context.WithCancel(context.Background())
	return &TCPTransport{
		addr:        addr,
		peers:       peers,
		conns:       make(map[uint64]net.Conn),
		connMu:      make(map[uint64]*sync.Mutex),
		logger:      &defaultLogger{},
		timeout:     5 * time.Second,
		dialing:     dialing,
		stopDialing: stopDialing,
	}
}

// SetLogger sets the logger. Call it before Listen.
func (t *TCPTransport) SetLogger(logger Logger) {
	t.mu.Lock()
	defer t.mu.Unlock()
	t.logger = logger
}

// SetTimeout sets the connection timeout.
func (t *TCPTransport) SetTimeout(d time.Duration) {
	t.mu.Lock()
	defer t.mu.Unlock()
	t.timeout = d
}

// getTimeout returns the connection timeout.
func (t *TCPTransport) getTimeout() time.Duration {
	t.mu.RLock()
	defer t.mu.RUnlock()
	return t.timeout
}

// LocalAddr returns the local address.
func (t *TCPTransport) LocalAddr() string {
	return t.addr
}

// writeMessage writes a message as [type:1][length:4][data:N].
func writeMessage(w io.Writer, msgType uint8, data []byte) error {
	if len(data) > maxMessageSize {
		return fmt.Errorf("%w: message of %d bytes, limit %d", ErrFieldTooLarge, len(data), maxMessageSize)
	}
	message := make([]byte, 0, messageHeaderSize+len(data))
	message = append(message, msgType)
	message = binary.LittleEndian.AppendUint32(message, uint32(len(data))) // #nosec G115 -- at most maxMessageSize
	_, err := w.Write(append(message, data...))
	return err
}

// readMessage reads a message that writeMessage wrote.
func readMessage(r io.Reader) (uint8, []byte, error) {
	header := make([]byte, messageHeaderSize)
	if _, err := io.ReadFull(r, header); err != nil {
		return 0, nil, err
	}
	length := binary.LittleEndian.Uint32(header[1:])
	if length > maxMessageSize {
		return 0, nil, fmt.Errorf("%w: message of %d bytes, limit %d", ErrFieldTooLarge, length, maxMessageSize)
	}
	data := make([]byte, length)
	if _, err := io.ReadFull(r, data); err != nil {
		return 0, nil, err
	}
	return header[0], data, nil
}

// Send sends an RPC message to a peer and waits for response.
func (t *TCPTransport) Send(peerID uint64, msgType uint8, data []byte) ([]byte, error) {
	// Serialize access to this peer's connection
	peerMu := t.peerMutex(peerID)
	peerMu.Lock()
	defer peerMu.Unlock()

	conn, err := t.connect(peerID)
	if err != nil {
		return nil, err
	}

	resp, err := exchange(conn, t.getTimeout(), msgType, data)
	if err != nil {
		return nil, errors.Join(err, t.removeConn(peerID))
	}
	return resp, nil
}

// SendAlone sends an RPC message on a connection of its own. A slow answer then
// does not hold up the heartbeats and votes, which share one connection.
func (t *TCPTransport) SendAlone(peerID uint64, msgType uint8, data []byte) (resp []byte, err error) {
	t.mu.RLock()
	addr, closed := t.peers[peerID], t.closed
	t.mu.RUnlock()
	if closed {
		return nil, ErrTransportClosed
	}
	if addr == "" {
		return nil, ErrConnectFailed
	}

	conn, err := t.dial(addr)
	if err != nil {
		return nil, err
	}
	defer fsutil.CloseInto(&err, conn)
	return exchange(conn, t.getTimeout(), msgType, data)
}

// dial connects to addr. It ends early when the transport closes.
func (t *TCPTransport) dial(addr string) (net.Conn, error) {
	dialer := net.Dialer{Timeout: t.getTimeout()}
	return dialer.DialContext(t.dialing, "tcp", addr)
}

// exchange sends one message on conn and returns the response.
func exchange(conn net.Conn, timeout time.Duration, msgType uint8, data []byte) ([]byte, error) {
	if err := conn.SetDeadline(time.Now().Add(timeout)); err != nil {
		return nil, err
	}
	if err := writeMessage(conn, msgType, data); err != nil {
		return nil, err
	}
	_, resp, err := readMessage(conn)
	return resp, err
}

// peerMutex returns the mutex that guards the connection to a peer.
func (t *TCPTransport) peerMutex(peerID uint64) *sync.Mutex {
	t.mu.Lock()
	defer t.mu.Unlock()
	peerMu, ok := t.connMu[peerID]
	if !ok {
		peerMu = &sync.Mutex{}
		t.connMu[peerID] = peerMu
	}
	return peerMu
}

// connect returns the open connection to a peer or dials a new one. The caller
// holds the mutex of the peer. The dial runs without t.mu, because an
// unreachable peer would otherwise block the heartbeats to all others.
func (t *TCPTransport) connect(peerID uint64) (net.Conn, error) {
	t.mu.RLock()
	conn, addr, closed := t.conns[peerID], t.peers[peerID], t.closed
	t.mu.RUnlock()

	switch {
	case closed:
		return nil, ErrTransportClosed
	case conn != nil:
		return conn, nil
	case addr == "":
		return nil, ErrConnectFailed
	}

	conn, err := t.dial(addr)
	if err != nil {
		return nil, err
	}

	t.mu.Lock()
	defer t.mu.Unlock()
	if t.closed {
		return nil, errors.Join(ErrTransportClosed, conn.Close())
	}
	t.conns[peerID] = conn
	return conn, nil
}

// Listen starts accepting connections and handling RPCs.
func (t *TCPTransport) Listen(handler RPCHandler) error {
	var err error
	t.listener, err = net.Listen("tcp", t.addr)
	if err != nil {
		return err
	}

	t.handler = handler

	t.wg.Add(1)
	go t.acceptLoop()

	return nil
}

func (t *TCPTransport) acceptLoop() {
	defer t.wg.Done()

	const minBackoff, maxBackoff = 100 * time.Millisecond, 5 * time.Second
	backoff := minBackoff

	for {
		conn, err := t.listener.Accept()
		if err != nil {
			if t.isClosed() {
				return
			}
			t.logger.Warn("raft accept failed", "error", err)
			time.Sleep(backoff)
			backoff = min(backoff*2, maxBackoff)
			continue
		}

		backoff = minBackoff

		t.wg.Add(1)
		go t.handleConn(conn)
	}
}

func (t *TCPTransport) isClosed() bool {
	t.mu.RLock()
	defer t.mu.RUnlock()
	return t.closed
}

// handleConn answers the messages of one peer until the connection ends.
func (t *TCPTransport) handleConn(conn net.Conn) {
	defer t.wg.Done()

	var err error
	for err == nil && !t.isClosed() {
		err = t.answer(conn)
	}
	// io.EOF is a peer that closed its connection between two messages.
	if err := errors.Join(err, conn.Close()); err != nil && !errors.Is(err, io.EOF) {
		t.logger.Debug("raft connection ended", "peer", conn.RemoteAddr().String(), "error", err)
	}
}

// answer reads one message, runs the handler and writes the response.
func (t *TCPTransport) answer(conn net.Conn) error {
	timeout := t.getTimeout()
	if err := conn.SetReadDeadline(time.Now().Add(timeout * 2)); err != nil {
		return err
	}
	msgType, data, err := readMessage(conn)
	if err != nil {
		return err
	}

	var resp []byte
	if t.handler != nil {
		resp = t.handler(msgType, data)
	}

	if err := conn.SetWriteDeadline(time.Now().Add(timeout)); err != nil {
		return err
	}
	return writeMessage(conn, msgType, resp)
}

// removeConn closes and forgets the connection to a peer.
func (t *TCPTransport) removeConn(peerID uint64) error {
	t.mu.Lock()
	defer t.mu.Unlock()
	return t.dropConn(peerID)
}

// dropConn is removeConn for a caller that holds t.mu.
func (t *TCPTransport) dropConn(peerID uint64) error {
	conn, ok := t.conns[peerID]
	if !ok {
		return nil
	}
	delete(t.conns, peerID)
	return conn.Close()
}

// Close shuts down the transport.
func (t *TCPTransport) Close() error {
	t.mu.Lock()
	if t.closed {
		t.mu.Unlock()
		return nil
	}
	t.closed = true
	t.stopDialing()

	var errs []error
	if t.listener != nil {
		errs = append(errs, t.listener.Close())
	}
	for peerID := range t.conns {
		errs = append(errs, t.dropConn(peerID))
	}
	t.mu.Unlock()

	// Wait for goroutines
	t.wg.Wait()

	return errors.Join(errs...)
}

// AddPeer adds a new peer to the transport.
func (t *TCPTransport) AddPeer(peerID uint64, addr string) {
	t.mu.Lock()
	defer t.mu.Unlock()
	if t.peers == nil {
		t.peers = make(map[uint64]string)
	}
	t.peers[peerID] = addr
}

// RemovePeer removes a peer from the transport.
func (t *TCPTransport) RemovePeer(peerID uint64) error {
	t.mu.Lock()
	defer t.mu.Unlock()

	delete(t.peers, peerID)
	return t.dropConn(peerID)
}

// InMemoryTransport implements Transport for testing.
type InMemoryTransport struct {
	addr    string
	network *InMemoryNetwork
	handler RPCHandler
	closed  bool
	mu      sync.RWMutex
}

// InMemoryNetwork simulates a network for testing.
type InMemoryNetwork struct {
	transports map[uint64]*InMemoryTransport
	mu         sync.RWMutex
}

// NewInMemoryNetwork creates a new in-memory network.
func NewInMemoryNetwork() *InMemoryNetwork {
	return &InMemoryNetwork{
		transports: make(map[uint64]*InMemoryTransport),
	}
}

// NewTransport creates a new in-memory transport for a node.
func (n *InMemoryNetwork) NewTransport(nodeID uint64, addr string) *InMemoryTransport {
	t := &InMemoryTransport{
		addr:    addr,
		network: n,
	}

	n.mu.Lock()
	n.transports[nodeID] = t
	n.mu.Unlock()

	return t
}

// Send sends an RPC to a peer.
func (t *InMemoryTransport) Send(peerID uint64, msgType uint8, data []byte) ([]byte, error) {
	t.mu.RLock()
	if t.closed {
		t.mu.RUnlock()
		return nil, ErrTransportClosed
	}
	t.mu.RUnlock()

	t.network.mu.RLock()
	peer, ok := t.network.transports[peerID]
	t.network.mu.RUnlock()

	if !ok {
		return nil, ErrConnectFailed
	}

	peer.mu.RLock()
	handler := peer.handler
	closed := peer.closed
	peer.mu.RUnlock()

	if closed || handler == nil {
		return nil, ErrConnectFailed
	}

	return handler(msgType, data), nil
}

// SendAlone is the same as Send, because no call of this transport waits for
// another one.
func (t *InMemoryTransport) SendAlone(peerID uint64, msgType uint8, data []byte) ([]byte, error) {
	return t.Send(peerID, msgType, data)
}

// Listen starts listening for RPCs.
func (t *InMemoryTransport) Listen(handler RPCHandler) error {
	t.mu.Lock()
	defer t.mu.Unlock()
	t.handler = handler
	return nil
}

// Close shuts down the transport.
func (t *InMemoryTransport) Close() error {
	t.mu.Lock()
	defer t.mu.Unlock()
	t.closed = true
	t.handler = nil
	return nil
}

// LocalAddr returns the local address.
func (t *InMemoryTransport) LocalAddr() string {
	return t.addr
}
