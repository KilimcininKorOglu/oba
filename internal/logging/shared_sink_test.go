package logging

import (
	"bytes"
	"encoding/json"
	"strings"
	"sync"
	"testing"

	"github.com/KilimcininKorOglu/oba/internal/testutil"
)

func newBufferLogger() (Logger, *bytes.Buffer) {
	var buf bytes.Buffer
	l := New(Config{Level: "error", Format: "text"})
	l.SetOutput(&buf)
	return l, &buf
}

// The parts of the server keep loggers for their source from the start. A new
// level or format must reach them.
func TestSettingsReachDerivedLoggers(t *testing.T) {
	root, buf := newBufferLogger()
	derived := root.WithSource("rest").WithUser("cn=alice").WithRequestID("7").WithFields("a", "b")

	derived.Info("hidden")
	testutil.Equal(t, "output at the level error", buf.String(), "")
	root.SetLevel(LevelInfo)
	root.SetFormat(FormatJSON)
	derived.Info("shown")
	var line map[string]any
	testutil.NoError(t, json.Unmarshal(buf.Bytes(), &line))
	testutil.Equal(t, "message", line["msg"], any("shown"))
	testutil.Equal(t, "field", line["a"], any("b"))

	var moved bytes.Buffer
	root.SetOutput(&moved)
	derived.Info("moved")
	if !strings.Contains(moved.String(), "moved") {
		t.Errorf("new output = %q, want the message", moved.String())
	}
}

// A log line after the store is closed is no failure of the store.
func TestDerivedLoggerStopsWithStore(t *testing.T) {
	root, buf := newBufferLogger()
	root.SetLevel(LevelInfo)
	store := openStore(t, LogStoreConfig{})
	root.SetStore(store)
	derived := root.WithSource("rest")
	derived.Info("stored")
	testutil.Equal(t, "stored entries", countLogs(t, store, QueryOptions{}), 1)

	testutil.NoError(t, root.CloseStore())
	derived.Info("after the close")
	if text := buf.String(); strings.Contains(text, "failed") || !strings.Contains(text, "after the close") {
		t.Errorf("output = %q, want the line without a failure", text)
	}
	if derived.GetStore() != nil {
		t.Error("the derived logger still has the closed store")
	}
}

// Many requests log at the same time while an administrator changes the level.
func TestConcurrentLogLinesStayWhole(t *testing.T) {
	root, buf := newBufferLogger()
	root.SetFormat(FormatJSON)
	var wg sync.WaitGroup
	for range 8 {
		derived := root.WithSource("rest")
		wg.Go(func() {
			for range 50 {
				derived.WithUser("cn=alice").Error("message", "key", "value")
				root.SetLevel(LevelInfo)
			}
		})
	}
	wg.Wait()

	lines := strings.Split(strings.TrimSpace(buf.String()), "\n")
	testutil.Equal(t, "lines", len(lines), 400)
	for _, line := range lines {
		if !json.Valid([]byte(line)) {
			t.Fatalf("broken line: %s", line)
		}
	}
}
