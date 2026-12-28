package logging

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"testing"
	"time"

	"github.com/KilimcininKorOglu/oba/internal/testutil"
)

var errNoAnswer = errors.New("no answer")

// collectorOf asks the stores of the servers 1, 2 and so on. A server without a
// function does not answer.
func collectorOf(servers ...func(question []byte) ([]byte, error)) *Collector {
	return NewCollector(func(_ context.Context, question []byte) []Reply {
		var replies []Reply
		for i, ask := range servers {
			reply := Reply{Node: uint64(i) + 1, Err: errNoAnswer}
			if ask != nil {
				reply.Data, reply.Err = ask(question)
			}
			replies = append(replies, reply)
		}
		return replies
	})
}

func from(store *LogStore) func([]byte) ([]byte, error) {
	return func(question []byte) ([]byte, error) { return AnswerQuestion(store, question) }
}

func messagesOf(entries []LogEntry) []string {
	var messages []string
	for _, entry := range entries {
		messages = append(messages, fmt.Sprintf("%d:%s", entry.Node, entry.Message))
	}
	return messages
}

// docs/cluster-design.md, Server Logs: the answers are merged by time, and the
// result names the servers that did not reply.
func TestCollectorMergesTheLogsOfAllServers(t *testing.T) {
	one, two := openStore(t, LogStoreConfig{MaxEntries: 10}), openStore(t, LogStoreConfig{MaxEntries: 20})
	for _, line := range []struct {
		store *LogStore
		text  string
	}{{one, "a"}, {two, "b"}, {two, "c"}, {one, "d"}, {two, "e"}} {
		testutil.NoError(t, line.store.Write("info", line.text, "ldap", "", "", map[string]any{"count": 2}))
		time.Sleep(time.Millisecond)
	}
	testutil.NoError(t, one.Write("error", "f", "rest", "", "", nil))
	logs := collectorOf(from(one), from(two), nil, from(nil))

	for _, tt := range []struct {
		opts  QueryOptions
		want  []string
		total int
	}{
		{QueryOptions{}, []string{"1:f", "2:e", "1:d", "2:c", "2:b", "1:a"}, 6},
		{QueryOptions{Limit: 2}, []string{"1:f", "2:e"}, 6},
		{QueryOptions{Offset: 2, Limit: 3}, []string{"1:d", "2:c", "2:b"}, 6},
		{QueryOptions{Offset: 5, Limit: 3}, []string{"1:a"}, 6},
		{QueryOptions{Offset: 9, Limit: 3}, nil, 6},
		{QueryOptions{Source: "ldap", Limit: 1}, []string{"2:e"}, 5},
	} {
		page := testutil.Must(logs.Query(t.Context(), tt.opts))(t)
		if got := messagesOf(page.Entries); !slices.Equal(got, tt.want) {
			t.Errorf("Query(%+v) = %v, want %v", tt.opts, got, tt.want)
		}
		testutil.Equal(t, "total", page.Total, tt.total)
		testutil.Equal(t, "servers without an answer", fmt.Sprint(page.Missing), "[3]")
	}

	stats, missing, err := logs.Stats(t.Context())
	testutil.NoError(t, err)
	testutil.Equal(t, "entries", stats.TotalEntries, 6)
	testutil.Equal(t, "limit", stats.MaxEntries, 30)
	testutil.Equal(t, "levels", fmt.Sprint(stats.ByLevel), "map[error:1 info:5]")
	testutil.Equal(t, "the oldest entry is before the newest", stats.OldestEntry.Before(stats.NewestEntry), true)
	testutil.Equal(t, "servers without an answer", fmt.Sprint(missing), "[3]")

	missing, err = logs.Clear(t.Context())
	testutil.NoError(t, err)
	testutil.Equal(t, "servers that did not clear", fmt.Sprint(missing), "[3]")
	testutil.Equal(t, "entries after the clear", countLogs(t, one, QueryOptions{})+countLogs(t, two, QueryOptions{}), 0)
}

func TestCollectorHandlesTheArchivesOfAllServers(t *testing.T) {
	one, two := openStore(t, LogStoreConfig{ArchiveDir: t.TempDir()}), openStore(t, LogStoreConfig{ArchiveDir: t.TempDir()})
	writeLogs(t, one, 2)
	writeLogs(t, two, 3)
	logs := collectorOf(from(one), from(two), nil)
	counts := func(files []ArchiveFile, missing []uint64, err error) string {
		t.Helper()
		testutil.NoError(t, err)
		text := fmt.Sprint(missing)
		for _, file := range files {
			text += fmt.Sprintf(" %d:%d", file.Node, file.Count)
		}
		return text
	}
	testutil.Equal(t, "archived", counts(logs.ArchiveNow(t.Context())), "[3] 1:2 2:3")
	testutil.Equal(t, "archives", counts(logs.Archives(t.Context())), "[3] 1:2 2:3")
	stats, _, err := logs.ArchiveStats(t.Context())
	testutil.NoError(t, err)
	testutil.Equal(t, "archive files", stats.ArchiveCount, 2)
	testutil.Equal(t, "archived entries", stats.TotalEntries, 5)

	stats, _, err = collectorOf(from(openStore(t, LogStoreConfig{}))).ArchiveStats(t.Context())
	testutil.NoError(t, err)
	testutil.Equal(t, "no archive", stats == nil, true)
}

func TestCollectorWithoutAnswers(t *testing.T) {
	for name, tt := range map[string]struct {
		logs *Collector
		want error
	}{
		"no server stores logs": {collectorOf(from(nil), nil), ErrStoreDisabled},
		"no server answers":     {collectorOf(nil, nil), errNoAnswer},
	} {
		if _, err := tt.logs.Query(t.Context(), QueryOptions{}); !errors.Is(err, tt.want) {
			t.Errorf("%s: Query = %v, want %v", name, err, tt.want)
		}
		if _, err := tt.logs.Clear(t.Context()); !errors.Is(err, tt.want) {
			t.Errorf("%s: Clear = %v, want %v", name, err, tt.want)
		}
	}
}

// An export takes several questions. Each entry comes exactly once, although the
// server writes new ones meanwhile.
func TestCollectorReadsLargeLogsInParts(t *testing.T) {
	const count = 2*questionPage + 7
	start := time.Now().Add(-time.Hour)
	var entries []LogEntry
	for i := range count {
		entries = append(entries, LogEntry{ID: uint64(i), Timestamp: start.Add(time.Duration(i) * time.Millisecond)})
	}
	logs := collectorOf(func(data []byte) ([]byte, error) {
		var q question
		if err := json.Unmarshal(data, &q); err != nil {
			return nil, err
		}
		var matching []LogEntry
		for _, entry := range entries {
			if q.Options.matches(entry) {
				matching = append(matching, entry)
			}
		}
		entries = append(entries, LogEntry{ID: uint64(len(entries)), Timestamp: time.Now()})
		part := q.Options.newestFirst(slices.Clone(matching))
		if len(part) > questionPage {
			return nil, fmt.Errorf("%d entries in one answer", len(part))
		}
		return json.Marshal(storeAnswer{Entries: part, Total: len(matching)})
	})
	page := testutil.Must(logs.Query(t.Context(), QueryOptions{}))(t)
	testutil.Equal(t, "entries", len(page.Entries), count)
	for i, entry := range page.Entries {
		if entry.ID != uint64(count-1-i) {
			t.Fatalf("entry %d has the ID %d, want %d", i, entry.ID, count-1-i)
		}
	}
	page = testutil.Must(logs.Query(t.Context(), QueryOptions{Offset: questionPage + 1, Limit: 3, EndTime: start.Add(time.Minute)}))(t)
	testutil.Equal(t, "entries of a late page", len(page.Entries), 3)
	testutil.Equal(t, "its first entry", page.Entries[0].ID, uint64(count-1-questionPage-1))
}
