package rest

import (
	"net"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/KilimcininKorOglu/oba/internal/logging"
)

// An operator must see in the log that the API stopped to accept connections.
func TestServeLogsUnexpectedEnd(t *testing.T) {
	logFile := filepath.Join(t.TempDir(), "oba.log")
	s := &Server{logger: logging.New(logging.Config{Level: "error", Format: "text", Output: logFile})}

	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("Listen: %v", err)
	}
	if err := listener.Close(); err != nil {
		t.Fatalf("close listener: %v", err)
	}
	s.serve(&http.Server{Addr: "127.0.0.1:8080"}, listener)

	data, err := os.ReadFile(logFile)
	if err != nil {
		t.Fatalf("read log: %v", err)
	}
	if !strings.Contains(string(data), "127.0.0.1:8080") {
		t.Errorf("log = %q, want an error that names the address", data)
	}
}
