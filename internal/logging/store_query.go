package logging

import (
	"bytes"
	"encoding/csv"
	"encoding/json"
	"sort"
	"strconv"
	"strings"
	"time"
)

// QueryOptions defines filters for querying logs.
type QueryOptions struct {
	Level          string
	Source         string
	User           string
	RequestID      string
	StartTime      time.Time
	EndTime        time.Time
	Search         string
	Offset         int
	Limit          int
	IncludeArchive bool // Include archived logs in search
}

// matches reports whether the entry passes every filter.
func (o QueryOptions) matches(entry LogEntry) bool {
	return matchesValue(o.Level, entry.Level) &&
		matchesValue(o.Source, entry.Source) &&
		matchesValue(o.User, entry.User) &&
		matchesValue(o.RequestID, entry.RequestID) &&
		o.matchesTime(entry.Timestamp) &&
		matchesSearch(entry, o.Search)
}

// matchesValue reports whether value passes the filter. An empty filter passes
// every value.
func matchesValue(filter, value string) bool {
	return filter == "" || filter == value
}

func (o QueryOptions) matchesTime(ts time.Time) bool {
	if !o.StartTime.IsZero() && ts.Before(o.StartTime) {
		return false
	}
	return o.EndTime.IsZero() || !ts.After(o.EndTime)
}

// matchesSearch checks if a log entry matches the search term.
// Searches in message, source, user, and field values.
func matchesSearch(entry LogEntry, search string) bool {
	search = strings.ToLower(search)
	contains := func(text string) bool {
		return strings.Contains(strings.ToLower(text), search)
	}

	if contains(entry.Message) || contains(entry.Source) || contains(entry.User) {
		return true
	}
	for _, value := range entry.Fields {
		if text, ok := value.(string); ok && contains(text) {
			return true
		}
	}
	return false
}

// newestFirst sorts entries by timestamp and returns the requested page.
func (o QueryOptions) newestFirst(entries []LogEntry) []LogEntry {
	sort.Slice(entries, func(i, j int) bool {
		return entries[i].Timestamp.After(entries[j].Timestamp)
	})

	if o.Offset > 0 {
		entries = entries[min(o.Offset, len(entries)):]
	}
	if o.Limit > 0 {
		entries = entries[:min(o.Limit, len(entries))]
	}
	return entries
}

// Query searches log entries with the given filters.
// It returns the requested page and the total number of matches.
func (s *LogStore) Query(opts QueryOptions) ([]LogEntry, int, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()

	if s.db == nil {
		return nil, 0, nil
	}

	var entries []LogEntry
	err := s.forEachEntry(func(_ string, entry LogEntry) {
		if opts.matches(entry) {
			entries = append(entries, entry)
		}
	})
	if err != nil {
		return nil, 0, err
	}

	if opts.IncludeArchive && s.archive != nil {
		archived, err := s.archive.query(opts)
		if err != nil {
			return nil, 0, err
		}
		entries = append(entries, archived...)
	}

	return opts.newestFirst(entries), len(entries), nil
}

// LogStoreStats contains statistics about the log store.
type LogStoreStats struct {
	TotalEntries int
	MaxEntries   int
	ByLevel      map[string]int
	OldestEntry  time.Time
	NewestEntry  time.Time
}

// GetStats returns statistics about the log store.
func (s *LogStore) GetStats() (LogStoreStats, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()

	stats := LogStoreStats{MaxEntries: s.maxEntries, ByLevel: make(map[string]int)}
	if s.db == nil {
		return stats, nil
	}

	err := s.forEachEntry(func(_ string, entry LogEntry) {
		stats.add(entry)
	})
	return stats, err
}

// add counts one entry.
func (st *LogStoreStats) add(entry LogEntry) {
	st.TotalEntries++
	if entry.Level != "" {
		st.ByLevel[entry.Level]++
	}
	if entry.Timestamp.IsZero() {
		return
	}
	if st.OldestEntry.IsZero() || entry.Timestamp.Before(st.OldestEntry) {
		st.OldestEntry = entry.Timestamp
	}
	if entry.Timestamp.After(st.NewestEntry) {
		st.NewestEntry = entry.Timestamp
	}
}

// Export exports logs in the specified format.
func Export(format string, entries []LogEntry) ([]byte, error) {
	switch format {
	case "json":
		return json.MarshalIndent(entries, "", "  ")
	case "jsonl":
		return encodeJSONLines(entries)
	case "csv":
		return encodeCSV(entries)
	default:
		return json.Marshal(entries)
	}
}

// encodeJSONLines encodes every entry as one line of JSON.
func encodeJSONLines(entries []LogEntry) ([]byte, error) {
	var buf bytes.Buffer
	encoder := json.NewEncoder(&buf)
	for _, entry := range entries {
		if err := encoder.Encode(entry); err != nil {
			return nil, err
		}
	}
	return buf.Bytes(), nil
}

// encodeCSV encodes the entries as RFC 4180 CSV with a header line. The last column
// holds the other fields as JSON.
func encodeCSV(entries []LogEntry) ([]byte, error) {
	var buf bytes.Buffer
	w := csv.NewWriter(&buf)
	w.UseCRLF = true // RFC 4180, 2.1
	records := [][]string{{"id", "timestamp", "level", "message", "request_id", "node", "source", "user", "fields"}}
	for _, entry := range entries {
		fields, err := csvFields(entry.Fields)
		if err != nil {
			return nil, err
		}
		records = append(records, []string{
			strconv.FormatUint(entry.ID, 10),
			entry.Timestamp.Format(time.RFC3339),
			entry.Level,
			csvText(entry.Message),
			csvText(entry.RequestID),
			strconv.FormatUint(entry.Node, 10),
			csvText(entry.Source),
			csvText(entry.User),
			fields,
		})
	}
	if err := w.WriteAll(records); err != nil {
		return nil, err
	}
	return buf.Bytes(), nil
}

func csvFields(fields map[string]any) (string, error) {
	if len(fields) == 0 {
		return "", nil
	}
	data, err := json.Marshal(fields)
	return string(data), err
}

// csvText keeps a spreadsheet from running a text as a formula. Everybody can put
// a text into the log, for example as the user of a failed login.
func csvText(text string) string {
	if text != "" && strings.ContainsRune("=+-@\t\r", rune(text[0])) {
		return "'" + text
	}
	return text
}
