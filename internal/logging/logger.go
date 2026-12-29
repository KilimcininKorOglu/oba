// Package logging provides structured logging for the Oba LDAP server.
package logging

import (
	"encoding/json"
	"fmt"
	"io"
	"maps"
	"os"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/KilimcininKorOglu/oba/internal/fsutil"
)

// Level represents the logging level.
type Level int

const (
	// LevelDebug is the most verbose level.
	LevelDebug Level = iota
	// LevelInfo is for informational messages.
	LevelInfo
	// LevelWarn is for warning messages.
	LevelWarn
	// LevelError is for error messages.
	LevelError
)

// String returns the string representation of the log level.
func (l Level) String() string {
	switch l {
	case LevelDebug:
		return "debug"
	case LevelInfo:
		return "info"
	case LevelWarn:
		return "warn"
	case LevelError:
		return "error"
	default:
		return "unknown"
	}
}

// ParseLevel parses a string into a Level.
func ParseLevel(s string) Level {
	switch s {
	case "debug":
		return LevelDebug
	case "info":
		return LevelInfo
	case "warn":
		return LevelWarn
	case "error":
		return LevelError
	default:
		return LevelInfo
	}
}

// Format represents the log output format.
type Format int

const (
	// FormatText outputs logs in human-readable text format.
	FormatText Format = iota
	// FormatJSON outputs logs in JSON format.
	FormatJSON
)

// ParseFormat parses a string into a Format.
func ParseFormat(s string) Format {
	switch s {
	case "json":
		return FormatJSON
	case "text":
		return FormatText
	default:
		return FormatText
	}
}

// Logger is the interface for structured logging.
type Logger interface {
	// Debug logs a debug message with optional key-value pairs.
	Debug(msg string, keysAndValues ...any)
	// Info logs an info message with optional key-value pairs.
	Info(msg string, keysAndValues ...any)
	// Warn logs a warning message with optional key-value pairs.
	Warn(msg string, keysAndValues ...any)
	// Error logs an error message with optional key-value pairs.
	Error(msg string, keysAndValues ...any)
	// WithRequestID returns a new logger with the given request ID.
	WithRequestID(requestID string) Logger
	// WithSource returns a new logger with the given source.
	WithSource(source string) Logger
	// WithUser returns a new logger with the given user DN.
	WithUser(user string) Logger
	// WithFields returns a new logger with the given fields.
	WithFields(keysAndValues ...any) Logger
	// SetLevel changes the log level at runtime.
	SetLevel(level Level)
	// SetFormat changes the log format at runtime.
	SetFormat(format Format)
	// SetOutput changes the log output at runtime.
	SetOutput(output io.Writer)
	// GetLevel returns the current log level.
	GetLevel() Level
	// GetFormat returns the current log format.
	GetFormat() Format
	// SetStore sets the log store for persistent logging.
	SetStore(store *LogStore)
	// GetStore returns the log store.
	GetStore() *LogStore
	// CloseStore closes the log store if it exists.
	CloseStore() error
}

// logger is the default implementation of Logger. The loggers that the With
// methods return share its sink, so a change of a setting reaches them too.
type logger struct {
	sink      *sink
	fields    map[string]any
	requestID string
	source    string
	user      string
}

// sink is where a logger and all loggers derived from it write.
type sink struct {
	mu       sync.RWMutex // guards settings
	settings sinkSettings
	lineMu   sync.Mutex // keeps the lines apart
}

type sinkSettings struct {
	level  Level
	format Format
	output io.Writer
	store  *LogStore
}

func newLogger(level Level, format Format, output io.Writer) *logger {
	return &logger{
		sink:   &sink{settings: sinkSettings{level: level, format: format, output: output}},
		fields: make(map[string]any),
	}
}

func (s *sink) get() sinkSettings {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return s.settings
}

func (s *sink) change(apply func(*sinkSettings)) {
	s.mu.Lock()
	defer s.mu.Unlock()
	apply(&s.settings)
}

// Config holds the logger configuration.
type Config struct {
	Level  string
	Format string
	Output string
}

// New creates a new Logger with the given configuration.
func New(cfg Config) Logger {
	var output io.Writer
	switch cfg.Output {
	case "", "stdout":
		output = os.Stdout
	case "stderr":
		output = os.Stderr
	default:
		// Try to open file, fall back to stdout on error
		f, err := fsutil.OpenFile(cfg.Output, os.O_CREATE|os.O_APPEND|os.O_WRONLY)
		if err != nil {
			output = os.Stdout
		} else {
			output = f
		}
	}

	return newLogger(ParseLevel(cfg.Level), ParseFormat(cfg.Format), output)
}

// NewDefault creates a new Logger with default settings.
func NewDefault() Logger {
	return newLogger(LevelInfo, FormatText, os.Stdout)
}

// NewNop creates a no-op logger that discards all output.
func NewNop() Logger {
	return &nopLogger{}
}

// Debug logs a debug message.
func (l *logger) Debug(msg string, keysAndValues ...any) {
	l.log(LevelDebug, msg, keysAndValues...)
}

// Info logs an info message.
func (l *logger) Info(msg string, keysAndValues ...any) {
	l.log(LevelInfo, msg, keysAndValues...)
}

// Warn logs a warning message.
func (l *logger) Warn(msg string, keysAndValues ...any) {
	l.log(LevelWarn, msg, keysAndValues...)
}

// Error logs an error message.
func (l *logger) Error(msg string, keysAndValues ...any) {
	l.log(LevelError, msg, keysAndValues...)
}

// WithRequestID returns a new logger with the given request ID.
func (l *logger) WithRequestID(requestID string) Logger {
	newLogger := l.clone()
	newLogger.requestID = requestID
	return newLogger
}

// WithSource returns a new logger with the given source.
func (l *logger) WithSource(source string) Logger {
	newLogger := l.clone()
	newLogger.source = source
	return newLogger
}

// WithUser returns a new logger with the given user DN.
func (l *logger) WithUser(user string) Logger {
	newLogger := l.clone()
	// Extract CN from DN (e.g., "cn=admin,dc=example,dc=com" -> "admin")
	newLogger.user = extractUsername(user)
	return newLogger
}

// extractUsername extracts the username from a DN.
func extractUsername(dn string) string {
	if dn == "" {
		return ""
	}
	// Find cn= prefix
	for _, part := range splitDN(dn) {
		if len(part) > 3 && (part[:3] == "cn=" || part[:3] == "CN=") {
			return part[3:]
		}
		if len(part) > 4 && (part[:4] == "uid=" || part[:4] == "UID=") {
			return part[4:]
		}
	}
	return dn
}

// splitDN splits a DN into parts.
func splitDN(dn string) []string {
	var parts []string
	var current string
	escaped := false
	for _, c := range dn {
		if escaped {
			current += string(c)
			escaped = false
			continue
		}
		if c == '\\' {
			escaped = true
			current += string(c)
			continue
		}
		if c == ',' {
			if current != "" {
				parts = append(parts, current)
			}
			current = ""
			continue
		}
		current += string(c)
	}
	if current != "" {
		parts = append(parts, current)
	}
	return parts
}

// WithFields returns a new logger with the given fields.
func (l *logger) WithFields(keysAndValues ...any) Logger {
	newLogger := l.clone()
	for i := 0; i < len(keysAndValues)-1; i += 2 {
		if key, ok := keysAndValues[i].(string); ok {
			newLogger.fields[key] = fieldValue(keysAndValues[i+1])
		}
	}
	return newLogger
}

// fieldValue returns the value to log for v. An error becomes its message,
// because most error types have no exported fields and JSON shows them as {}.
func fieldValue(v any) any {
	if err, ok := v.(error); ok {
		return err.Error()
	}
	return v
}

// SetLevel changes the log level at runtime.
func (l *logger) SetLevel(level Level) {
	l.sink.change(func(s *sinkSettings) { s.level = level })
}

// SetFormat changes the log format at runtime.
func (l *logger) SetFormat(format Format) {
	l.sink.change(func(s *sinkSettings) { s.format = format })
}

// SetOutput changes the log output at runtime.
func (l *logger) SetOutput(output io.Writer) {
	l.sink.change(func(s *sinkSettings) { s.output = output })
}

// GetLevel returns the current log level.
func (l *logger) GetLevel() Level {
	return l.sink.get().level
}

// GetFormat returns the current log format.
func (l *logger) GetFormat() Format {
	return l.sink.get().format
}

// SetStore sets the log store for persistent logging.
func (l *logger) SetStore(store *LogStore) {
	l.sink.change(func(s *sinkSettings) { s.store = store })
}

// GetStore returns the log store.
func (l *logger) GetStore() *LogStore {
	return l.sink.get().store
}

// CloseStore closes the log store if it exists.
func (l *logger) CloseStore() error {
	var store *LogStore
	l.sink.change(func(s *sinkSettings) { store, s.store = s.store, nil })
	if store == nil {
		return nil
	}
	return store.Close()
}

// clone creates a logger with the same sink and a copy of the fields.
func (l *logger) clone() *logger {
	newLogger := *l
	newLogger.fields = maps.Clone(l.fields)
	return &newLogger
}

// log writes a log entry. It holds no lock while the store writes, because the
// store waits for the disk.
func (l *logger) log(level Level, msg string, keysAndValues ...any) {
	settings := l.sink.get()
	if level < settings.level {
		return
	}

	// Build the log entry
	entry := make(map[string]any)
	entry["ts"] = time.Now().UTC().Format(time.RFC3339)
	entry["level"] = level.String()
	entry["msg"] = msg

	// Add base fields
	maps.Copy(entry, l.fields)

	// Add key-value pairs
	for i := 0; i < len(keysAndValues)-1; i += 2 {
		if key, ok := keysAndValues[i].(string); ok {
			entry[key] = fieldValue(keysAndValues[i+1])
		}
	}

	// These come last, so no field can take their place.
	for key, value := range map[string]string{"request_id": l.requestID, "source": l.source, "user": l.user} {
		if value != "" {
			entry[key] = value
		}
	}

	l.emit(settings, entry)

	if err := l.persist(settings.store, level, msg, entry); err != nil {
		l.emit(settings, map[string]any{
			"ts":    entry["ts"],
			"level": LevelError.String(),
			"msg":   "log store write failed",
			"error": err.Error(),
		})
	}
}

// persist writes the entry to the log store when one is set.
func (l *logger) persist(store *LogStore, level Level, msg string, entry map[string]any) error {
	if store == nil {
		return nil
	}
	fields := make(map[string]any)
	for k, v := range entry {
		switch k {
		case "ts", "level", "msg", "request_id", "source", "user":
		default:
			fields[k] = v
		}
	}
	return store.Write(level.String(), msg, l.source, l.user, l.requestID, fields)
}

// emit formats the entry and writes it to the log output.
func (l *logger) emit(settings sinkSettings, entry map[string]any) {
	line := ""
	if settings.format == FormatJSON {
		data, err := json.Marshal(entry)
		if err != nil {
			data = fmt.Appendf(nil, `{"ts":%q,"level":"error","msg":"failed to marshal log entry"}`, entry["ts"])
		}
		line = string(data)
	} else {
		line = formatText(entry)
	}

	l.sink.lineMu.Lock()
	defer l.sink.lineMu.Unlock()
	if _, err := fmt.Fprintln(settings.output, line); err != nil {
		reportError("write log line", err)
	}
}

// reportError reports a failure of the logger itself, which it cannot log.
func reportError(action string, err error) {
	if _, werr := fmt.Fprintf(os.Stderr, "logging: %s: %v\n", action, err); werr != nil {
		return // stderr itself is broken; no channel is left
	}
}

// textOrder holds the keys that a text line starts with, in this order.
var textOrder = []string{"request_id", "source", "user"}

// formatText formats a log entry as one line of text. The other fields follow in
// the order of their names.
func formatText(entry map[string]any) string {
	msg := fmt.Sprint(entry["msg"])
	if strings.ContainsFunc(msg, isUnprintable) {
		msg = strconv.Quote(msg)
	}
	var result strings.Builder
	fmt.Fprintf(&result, "%s [%s] %s", entry["ts"], entry["level"], msg)

	written := append([]string{"ts", "level", "msg"}, textOrder...)
	names := slices.DeleteFunc(slices.Sorted(maps.Keys(entry)), func(name string) bool { return slices.Contains(written, name) })
	for _, name := range slices.Concat(textOrder, names) {
		if value, found := entry[name]; found {
			fmt.Fprintf(&result, " %s=%s", name, textValue(value))
		}
	}
	return result.String()
}

// textValue returns a value for a text line. One with a space, a quote or a control
// character is quoted, because clients choose some of the values, such as the name
// of a login, and must not be able to write a field or a line of their own.
func textValue(v any) string {
	text := fmt.Sprint(v)
	if text == "" || strings.ContainsFunc(text, func(r rune) bool { return r == ' ' || r == '"' || isUnprintable(r) }) {
		return strconv.Quote(text)
	}
	return text
}

func isUnprintable(r rune) bool { return r == utf8.RuneError || !unicode.IsPrint(r) }

// nopLogger is a no-op logger that discards all output.
type nopLogger struct{}

func (n *nopLogger) Debug(_ string, _ ...any)      {}
func (n *nopLogger) Info(_ string, _ ...any)       {}
func (n *nopLogger) Warn(_ string, _ ...any)       {}
func (n *nopLogger) Error(_ string, _ ...any)      {}
func (n *nopLogger) WithRequestID(_ string) Logger { return n }
func (n *nopLogger) WithSource(_ string) Logger    { return n }
func (n *nopLogger) WithUser(_ string) Logger      { return n }
func (n *nopLogger) WithFields(_ ...any) Logger    { return n }
func (n *nopLogger) SetLevel(_ Level)              {}
func (n *nopLogger) SetFormat(_ Format)            {}
func (n *nopLogger) SetOutput(_ io.Writer)         {}
func (n *nopLogger) GetLevel() Level               { return LevelInfo }
func (n *nopLogger) GetFormat() Format             { return FormatText }
func (n *nopLogger) SetStore(_ *LogStore)          {}
func (n *nopLogger) GetStore() *LogStore           { return nil }
func (n *nopLogger) CloseStore() error             { return nil }
