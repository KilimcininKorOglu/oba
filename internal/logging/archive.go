package logging

import (
	"bufio"
	"bytes"
	"compress/gzip"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/KilimcininKorOglu/oba/internal/fsutil"
)

const (
	// archiveTimeLayout formats the two times in an archive file name.
	archiveTimeLayout = "20060102_150405"

	// maxArchiveLine limits one archived entry.
	maxArchiveLine = 1024 * 1024
)

// ArchiveConfig holds configuration for log archiving.
type ArchiveConfig struct {
	Enabled    bool          // Enable archiving
	ArchiveDir string        // Directory for archive files
	MaxAge     time.Duration // Max age before archiving (e.g., 7 days)
	MaxSize    int64         // Max active log size in bytes before archiving
	Compress   bool          // Compress archive files with gzip
	RetainDays int           // Days to retain archives (0 = forever)
}

// DefaultArchiveConfig returns default archive configuration.
func DefaultArchiveConfig() ArchiveConfig {
	return ArchiveConfig{
		Enabled:    false,
		MaxAge:     7 * 24 * time.Hour, // 7 days
		MaxSize:    100 * 1024 * 1024,  // 100MB
		Compress:   true,
		RetainDays: 0, // Keep forever
	}
}

// LogArchive manages archived log files.
type LogArchive struct {
	config ArchiveConfig
	mu     sync.RWMutex
	counts map[string]int // entries of each archive, by file name
}

// NewLogArchive creates a new log archive manager.
func NewLogArchive(config ArchiveConfig) (*LogArchive, error) {
	if !config.Enabled {
		return nil, nil
	}

	if config.ArchiveDir == "" {
		return nil, fmt.Errorf("archive directory required")
	}

	// Create archive directory if not exists
	if err := fsutil.MkdirAll(config.ArchiveDir); err != nil {
		return nil, fmt.Errorf("failed to create archive directory: %w", err)
	}

	return &LogArchive{config: config, counts: make(map[string]int)}, nil
}

// ArchiveFile represents a single archive file.
type ArchiveFile struct {
	Node       uint64    `json:"node,omitempty"` // The server that has the file, set by a Collector
	Name       string    `json:"name"`
	Path       string    `json:"path"`
	Size       int64     `json:"size"`
	StartTime  time.Time `json:"start_time"`
	EndTime    time.Time `json:"end_time"`
	Count      int       `json:"count"`
	Compressed bool      `json:"compressed"`
}

// Archive writes log entries to a new archive file.
func (a *LogArchive) Archive(entries []LogEntry) (*ArchiveFile, error) {
	a.mu.Lock()
	defer a.mu.Unlock()

	if len(entries) == 0 {
		return nil, nil
	}

	// Sort entries by timestamp
	sort.Slice(entries, func(i, j int) bool {
		return entries[i].Timestamp.Before(entries[j].Timestamp)
	})

	data, err := encodeJSONLines(entries)
	if err != nil {
		return nil, fmt.Errorf("failed to encode entries: %w", err)
	}
	if a.config.Compress {
		if data, err = compress(data); err != nil {
			return nil, fmt.Errorf("failed to compress entries: %w", err)
		}
	}

	archive := &ArchiveFile{
		Size:       int64(len(data)),
		StartTime:  entries[0].Timestamp,
		EndTime:    entries[len(entries)-1].Timestamp,
		Count:      len(entries),
		Compressed: a.config.Compress,
	}
	if archive.Name, err = a.freeName(archive.StartTime, archive.EndTime); err != nil {
		return nil, err
	}
	archive.Path = filepath.Join(a.config.ArchiveDir, archive.Name)

	if err := fsutil.WriteFile(archive.Path, data); err != nil {
		return nil, fmt.Errorf("failed to write archive file: %w", err)
	}
	return archive, nil
}

// freeName returns an unused file name for the time range:
// logs_YYYYMMDD_HHMMSS_YYYYMMDD_HHMMSS[_N].json[.gz]. Two archives can cover
// the same seconds, and the second must not replace the first.
func (a *LogArchive) freeName(start, end time.Time) (string, error) {
	base := fmt.Sprintf("logs_%s_%s", start.Format(archiveTimeLayout), end.Format(archiveTimeLayout))
	ext := ".json"
	if a.config.Compress {
		ext += ".gz"
	}

	name := base + ext
	for n := 1; ; n++ {
		_, err := os.Stat(filepath.Join(a.config.ArchiveDir, name))
		if errors.Is(err, os.ErrNotExist) {
			return name, nil
		}
		if err != nil {
			return "", err
		}
		name = fmt.Sprintf("%s_%d%s", base, n, ext)
	}
}

// compress returns data as a gzip stream.
func compress(data []byte) ([]byte, error) {
	var buf bytes.Buffer
	gzWriter := gzip.NewWriter(&buf)
	if _, err := gzWriter.Write(data); err != nil {
		return nil, err
	}
	if err := gzWriter.Close(); err != nil {
		return nil, err
	}
	return buf.Bytes(), nil
}

// ListArchives returns all archive files with the number of their entries.
func (a *LogArchive) ListArchives() ([]ArchiveFile, error) {
	a.mu.Lock()
	defer a.mu.Unlock()

	archives, err := a.list()
	if err != nil {
		return nil, err
	}
	for i := range archives {
		if archives[i].Count, err = a.count(archives[i]); err != nil {
			return nil, fmt.Errorf("count the entries of %s: %w", archives[i].Name, err)
		}
	}
	return archives, nil
}

// count returns the number of entries in an archive. It reads each file once,
// because an archive never changes. The caller holds a.mu for writing.
func (a *LogArchive) count(archive ArchiveFile) (int, error) {
	if count, known := a.counts[archive.Name]; known {
		return count, nil
	}
	entries, err := readArchive(archive.Path, QueryOptions{})
	if err != nil {
		return 0, err
	}
	a.counts[archive.Name] = len(entries)
	return len(entries), nil
}

// list returns all archive files, newest first, without a count, because that
// needs the content of each file. The caller holds a.mu.
func (a *LogArchive) list() ([]ArchiveFile, error) {
	entries, err := os.ReadDir(a.config.ArchiveDir)
	if err != nil {
		if os.IsNotExist(err) {
			return nil, nil
		}
		return nil, err
	}

	var archives []ArchiveFile
	for _, entry := range entries {
		name := entry.Name()
		if entry.IsDir() || !strings.HasPrefix(name, "logs_") {
			continue
		}

		info, err := entry.Info()
		if errors.Is(err, os.ErrNotExist) {
			continue // removed since ReadDir
		}
		if err != nil {
			return nil, err
		}

		start, end, err := parseArchiveFilename(name)
		if err != nil {
			continue // not a file this package wrote
		}

		archives = append(archives, ArchiveFile{
			Name:       name,
			Path:       filepath.Join(a.config.ArchiveDir, name),
			Size:       info.Size(),
			StartTime:  start,
			EndTime:    end,
			Compressed: strings.HasSuffix(name, ".gz"),
		})
	}

	sort.Slice(archives, func(i, j int) bool {
		return archives[i].StartTime.After(archives[j].StartTime)
	})
	return archives, nil
}

// parseArchiveFilename extracts timestamps from archive filename.
// The format is described at freeName.
func parseArchiveFilename(name string) (start, end time.Time, err error) {
	name = strings.TrimPrefix(name, "logs_")
	name = strings.TrimSuffix(name, ".gz")
	name = strings.TrimSuffix(name, ".json")

	parts := strings.Split(name, "_")
	if len(parts) < 4 {
		return start, end, fmt.Errorf("invalid archive name: %s", name)
	}
	if start, err = time.Parse(archiveTimeLayout, parts[0]+"_"+parts[1]); err != nil {
		return start, end, err
	}
	end, err = time.Parse(archiveTimeLayout, parts[2]+"_"+parts[3])
	return start, end, err
}

// QueryArchive searches entries in a specific archive file.
func (a *LogArchive) QueryArchive(archivePath string, opts QueryOptions) ([]LogEntry, error) {
	a.mu.RLock()
	defer a.mu.RUnlock()
	return readArchive(archivePath, opts)
}

func readArchive(archivePath string, opts QueryOptions) (entries []LogEntry, err error) {
	file, err := os.Open(archivePath) // #nosec G304 -- callers pass paths that ListArchives found
	if err != nil {
		return nil, err
	}
	defer func() { err = errors.Join(err, file.Close()) }()

	if !strings.HasSuffix(archivePath, ".gz") {
		return scanArchive(file, opts)
	}

	gzReader, err := gzip.NewReader(file)
	if err != nil {
		return nil, err
	}
	defer func() { err = errors.Join(err, gzReader.Close()) }()
	return scanArchive(gzReader, opts)
}

// scanArchive returns the matching entries of an archive stream.
func scanArchive(r io.Reader, opts QueryOptions) ([]LogEntry, error) {
	var entries []LogEntry
	scanner := bufio.NewScanner(r)
	scanner.Buffer(nil, maxArchiveLine)

	for scanner.Scan() {
		var entry LogEntry
		if err := json.Unmarshal(scanner.Bytes(), &entry); err != nil {
			return nil, err
		}
		if opts.matches(entry) {
			entries = append(entries, entry)
		}
	}
	return entries, scanner.Err()
}

// QueryAllArchives searches entries across all archive files within time range.
func (a *LogArchive) QueryAllArchives(opts QueryOptions) ([]LogEntry, int, error) {
	entries, err := a.query(opts)
	if err != nil {
		return nil, 0, err
	}
	return opts.newestFirst(entries), len(entries), nil
}

// query returns every matching entry of the archives in the time range.
func (a *LogArchive) query(opts QueryOptions) ([]LogEntry, error) {
	a.mu.RLock()
	archives, err := a.list()
	a.mu.RUnlock()
	if err != nil {
		return nil, err
	}

	var all []LogEntry
	for _, archive := range archives {
		if !archive.overlaps(opts) {
			continue
		}
		entries, err := a.QueryArchive(archive.Path, opts)
		if errors.Is(err, os.ErrNotExist) {
			continue // removed since ListArchives
		}
		if err != nil {
			return nil, fmt.Errorf("read archive %s: %w", archive.Name, err)
		}
		all = append(all, entries...)
	}
	return all, nil
}

// overlaps reports whether the archive can hold entries of the time range.
// The file name holds whole seconds, so the archive ends within the second
// after EndTime.
func (f ArchiveFile) overlaps(opts QueryOptions) bool {
	if !opts.StartTime.IsZero() && f.EndTime.Add(time.Second).Before(opts.StartTime) {
		return false
	}
	return opts.EndTime.IsZero() || !f.StartTime.After(opts.EndTime)
}

// CleanupOldArchives removes archives older than retention period.
func (a *LogArchive) CleanupOldArchives() (int, error) {
	if a.config.RetainDays <= 0 {
		return 0, nil // Keep forever
	}

	a.mu.Lock()
	defer a.mu.Unlock()

	archives, err := a.list()
	if err != nil {
		return 0, err
	}

	cutoff := time.Now().AddDate(0, 0, -a.config.RetainDays)
	deleted := 0
	var errs []error
	for _, archive := range archives {
		if !archive.EndTime.Before(cutoff) {
			continue
		}
		if err := os.Remove(archive.Path); err != nil {
			errs = append(errs, err)
			continue
		}
		delete(a.counts, archive.Name) // A later archive can get the same name.
		deleted++
	}
	return deleted, errors.Join(errs...)
}

// GetArchiveStats returns statistics about archives.
func (a *LogArchive) GetArchiveStats() (*ArchiveStats, error) {
	archives, err := a.ListArchives()
	if err != nil {
		return nil, err
	}

	stats := &ArchiveStats{ArchiveCount: len(archives)}
	for _, archive := range archives {
		stats.TotalSize += archive.Size
		stats.TotalEntries += archive.Count

		if stats.OldestArchive.IsZero() || archive.StartTime.Before(stats.OldestArchive) {
			stats.OldestArchive = archive.StartTime
		}
		if archive.EndTime.After(stats.NewestArchive) {
			stats.NewestArchive = archive.EndTime
		}
	}
	return stats, nil
}

// ArchiveStats contains statistics about log archives.
type ArchiveStats struct {
	ArchiveCount  int       `json:"archive_count"`
	TotalSize     int64     `json:"total_size"`
	TotalEntries  int       `json:"total_entries"`
	OldestArchive time.Time `json:"oldest_archive"`
	NewestArchive time.Time `json:"newest_archive"`
}
