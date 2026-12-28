package logging

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"slices"
	"time"
)

// questionPage is how many entries a server returns for one question, so that a
// large export does not travel as one message.
const questionPage = 5000

// ErrStoreDisabled means that no server stores its logs.
var ErrStoreDisabled = errors.New("log storage is not enabled")

// operation is what a question wants of the log store of a server.
type operation string

const (
	opQuery        operation = "query"
	opStats        operation = "stats"
	opClear        operation = "clear"
	opArchives     operation = "archives"
	opArchiveStats operation = "archiveStats"
	opArchive      operation = "archive"
	opCleanup      operation = "cleanup"
)

type question struct {
	Operation operation
	Options   QueryOptions
}

// storeAnswer is the answer of one server. Only the fields of the operation are set.
type storeAnswer struct {
	node uint64

	Disabled     bool          `json:",omitempty"`
	Entries      []LogEntry    `json:",omitempty"`
	Total        int           `json:",omitempty"`
	Stats        LogStoreStats `json:",omitzero"`
	Archives     []ArchiveFile `json:",omitempty"`
	ArchiveStats *ArchiveStats `json:",omitempty"`
	Deleted      int           `json:",omitempty"`
}

// AnswerQuestion answers the question of a Collector from the store of this
// server. The store can be nil.
func AnswerQuestion(store *LogStore, data []byte) ([]byte, error) {
	var q question
	if err := json.Unmarshal(data, &q); err != nil {
		return nil, err
	}
	if store == nil {
		return json.Marshal(storeAnswer{Disabled: true})
	}
	answer, err := store.answer(q)
	if err != nil {
		return nil, err
	}
	return json.Marshal(answer)
}

func (s *LogStore) answer(q question) (answer storeAnswer, err error) {
	switch q.Operation {
	case opQuery:
		answer.Entries, answer.Total, err = s.Query(q.Options)
	case opStats:
		answer.Stats, err = s.GetStats()
	case opClear:
		err = s.Clear()
	case opArchives:
		answer.Archives, err = s.ListArchives()
	case opArchiveStats:
		answer.ArchiveStats, err = s.GetArchiveStats()
	case opArchive:
		var file *ArchiveFile
		if file, err = s.ArchiveNow(); file != nil {
			answer.Archives = []ArchiveFile{*file}
		}
	case opCleanup:
		answer.Deleted, err = s.CleanupOldArchives()
	default:
		err = fmt.Errorf("unknown log operation %q", q.Operation)
	}
	return answer, err
}

// Reply is the answer of one server to a question.
type Reply struct {
	Node uint64
	Data []byte
	Err  error
}

// Collector reads and changes the logs of all servers of a cluster. Each server
// keeps its own logs.
type Collector struct {
	ask func(ctx context.Context, question []byte) []Reply
}

// NewCollector returns a collector. Ask brings a question to every server, which
// answers it with AnswerQuestion.
func NewCollector(ask func(ctx context.Context, question []byte) []Reply) *Collector {
	return &Collector{ask: ask}
}

// NewStoreCollector returns the collector of a server that works alone.
func NewStoreCollector(store func() *LogStore) *Collector {
	return NewCollector(func(_ context.Context, question []byte) []Reply {
		data, err := AnswerQuestion(store(), question)
		return []Reply{{Data: data, Err: err}}
	})
}

// each asks all servers. Missing are the servers that gave no answer. It fails
// when no server answered or none stores logs.
func (c *Collector) each(ctx context.Context, q question) (answers []storeAnswer, missing []uint64, err error) {
	data, err := json.Marshal(q)
	if err != nil {
		return nil, nil, err
	}
	var failures []error
	disabled := false
	for _, reply := range c.ask(ctx, data) {
		var answer storeAnswer
		if reply.Err == nil {
			reply.Err = json.Unmarshal(reply.Data, &answer)
		}
		switch {
		case reply.Err != nil:
			missing = append(missing, reply.Node)
			failures = append(failures, fmt.Errorf("server %d: %w", reply.Node, reply.Err))
		case answer.Disabled:
			disabled = true
		default:
			answer.node = reply.Node
			answers = append(answers, answer)
		}
	}
	switch {
	case len(answers) > 0:
		return answers, missing, nil
	case disabled:
		return nil, missing, ErrStoreDisabled
	}
	return nil, missing, errors.Join(failures...)
}

// LogPage is a part of the logs of all servers, the newest entry first.
type LogPage struct {
	Entries []LogEntry
	Total   int
	Missing []uint64 // The servers that gave no answer
}

// Query returns the entries that match, of all servers together.
func (c *Collector) Query(ctx context.Context, opts QueryOptions) (LogPage, error) {
	wanted := opts.Offset + opts.Limit // The page can come from one server alone.
	if opts.Limit == 0 {
		wanted = math.MaxInt
	}
	ask := opts
	if wanted > questionPage && ask.EndTime.IsZero() {
		ask.EndTime = time.Now() // A new entry would move those of the next question.
	}
	page := LogPage{Entries: []LogEntry{}}
	for ask.Offset = 0; ask.Offset < wanted; ask.Offset += questionPage {
		ask.Limit = min(questionPage, wanted-ask.Offset)
		answers, missing, err := c.each(ctx, question{Operation: opQuery, Options: ask})
		if err != nil {
			return LogPage{}, err
		}
		page.Missing = append(page.Missing, missing...)
		if more := page.add(answers, ask); !more {
			break
		}
	}
	slices.Sort(page.Missing)
	page.Missing = slices.Compact(page.Missing)
	page.Entries = opts.newestFirst(page.Entries)
	return page, nil
}

// add takes the answers to one question and tells if a server has more entries.
func (p *LogPage) add(answers []storeAnswer, asked QueryOptions) (more bool) {
	for _, answer := range answers {
		for i := range answer.Entries {
			answer.Entries[i].Node = answer.node
		}
		p.Entries = append(p.Entries, answer.Entries...)
		if asked.Offset == 0 {
			p.Total += answer.Total
		}
		more = more || len(answer.Entries) == asked.Limit
	}
	return more
}

// Stats returns the sums of all servers.
func (c *Collector) Stats(ctx context.Context) (LogStoreStats, []uint64, error) {
	sum := LogStoreStats{ByLevel: make(map[string]int)}
	answers, missing, err := c.each(ctx, question{Operation: opStats})
	for _, answer := range answers {
		sum.TotalEntries += answer.Stats.TotalEntries
		sum.MaxEntries += answer.Stats.MaxEntries
		for level, count := range answer.Stats.ByLevel {
			sum.ByLevel[level] += count
		}
		sum.OldestEntry = earlier(sum.OldestEntry, answer.Stats.OldestEntry)
		sum.NewestEntry = later(sum.NewestEntry, answer.Stats.NewestEntry)
	}
	return sum, missing, err
}

func earlier(a, b time.Time) time.Time {
	if a.IsZero() || !b.IsZero() && b.Before(a) {
		return b
	}
	return a
}

func later(a, b time.Time) time.Time {
	if b.After(a) {
		return b
	}
	return a
}

// Clear removes the entries of all servers.
func (c *Collector) Clear(ctx context.Context) (missing []uint64, err error) {
	_, missing, err = c.each(ctx, question{Operation: opClear})
	return missing, err
}

// Archives returns the archive files of all servers.
func (c *Collector) Archives(ctx context.Context) ([]ArchiveFile, []uint64, error) {
	return c.files(ctx, opArchives)
}

// ArchiveNow moves the entries of each server to an archive file on that server.
func (c *Collector) ArchiveNow(ctx context.Context) ([]ArchiveFile, []uint64, error) {
	return c.files(ctx, opArchive)
}

func (c *Collector) files(ctx context.Context, op operation) ([]ArchiveFile, []uint64, error) {
	answers, missing, err := c.each(ctx, question{Operation: op})
	files := []ArchiveFile{}
	for _, answer := range answers {
		for _, file := range answer.Archives {
			file.Node = answer.node
			files = append(files, file)
		}
	}
	return files, missing, err
}

// ArchiveStats returns the sums of all servers, or nil when none has an archive.
func (c *Collector) ArchiveStats(ctx context.Context) (*ArchiveStats, []uint64, error) {
	answers, missing, err := c.each(ctx, question{Operation: opArchiveStats})
	var sum *ArchiveStats
	for _, answer := range answers {
		stats := answer.ArchiveStats
		if stats == nil {
			continue
		}
		if sum == nil {
			sum = &ArchiveStats{}
		}
		sum.ArchiveCount += stats.ArchiveCount
		sum.TotalSize += stats.TotalSize
		sum.TotalEntries += stats.TotalEntries
		sum.OldestArchive = earlier(sum.OldestArchive, stats.OldestArchive)
		sum.NewestArchive = later(sum.NewestArchive, stats.NewestArchive)
	}
	return sum, missing, err
}

// Cleanup removes the old archive files of all servers and returns their number.
func (c *Collector) Cleanup(ctx context.Context) (deleted int, missing []uint64, err error) {
	answers, missing, err := c.each(ctx, question{Operation: opCleanup})
	for _, answer := range answers {
		deleted += answer.Deleted
	}
	return deleted, missing, err
}
