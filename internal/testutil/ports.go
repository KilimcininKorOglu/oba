package testutil

import (
	"errors"
	"fmt"
	"net"
	"os"
	"sync"
	"syscall"
	"testing"
)

const (
	// The ports are below the range from which the system takes the ports of
	// outgoing connections. Otherwise a connection could take a port before the
	// server starts, or while it restarts.
	firstPort  = 20000
	portBlock  = 200
	portBlocks = 60
)

// ports is the block of this process. The guard listens on its first port as long
// as the process runs, so tests of other packages that run at the same time take
// another block.
var ports struct {
	sync.Mutex
	guard net.Listener
	first int
	last  int // the last one given out, relative to first
}

// FreeAddr returns a local address that no one listens on, each time another one.
func FreeAddr(t *testing.T) string {
	t.Helper()
	ports.Lock()
	defer ports.Unlock()
	if ports.guard == nil {
		takeBlock(t)
	}
	for range portBlock {
		ports.last = ports.last%(portBlock-1) + 1
		if listener := listen(t, ports.first+ports.last); listener != nil {
			NoError(t, listener.Close())
			return listener.Addr().String()
		}
	}
	t.Fatal("no free port")
	return ""
}

func takeBlock(t *testing.T) {
	t.Helper()
	for i := range portBlocks {
		ports.first = firstPort + (os.Getpid()+i)%portBlocks*portBlock
		if ports.guard = listen(t, ports.first); ports.guard != nil {
			return
		}
	}
	t.Fatal("no free block of ports")
}

// listen returns nil when the port is in use.
func listen(t *testing.T, port int) net.Listener {
	t.Helper()
	listener, err := net.Listen("tcp", fmt.Sprintf("127.0.0.1:%d", port))
	if errors.Is(err, syscall.EADDRINUSE) {
		return nil
	}
	NoError(t, err)
	return listener
}
