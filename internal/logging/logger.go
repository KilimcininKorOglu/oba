// Package logging provides structured logging for the Oba LDAP server.
package logging

import (
	"encoding/json"
	"fmt"
	"io"
	"maps"
	"os"
	"sync"
	"time"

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
	Debug(msg string, keysAndValues ...interface{})
	// Info logs an info message with optional key-value pairs.
	Info(msg string, keysAndValues ...interface{})
	// Warn logs a warning message with optional key-value pairs.
	Warn(msg string, keysAndValues ...interface{})
	// Error logs an error message with optional key-value pairs.
	Error(msg string, keysAndValues ...interface{})
	// WithRequestID returns a new logger with the given request ID.
	WithRequestID(requestID string) Logger
	// WithSource returns a new logger with the given source.
	WithSource(source string) Logger
	// WithUser returns a new logger with the given user DN.
	WithUser(user string) Logger
	// WithFields returns a new logger with the given fields.
	WithFields(keysAndValues ...interface{}) Logger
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

// logger is the default implementation of Logger.
type logger struct {
	level     Level
	format    Format
	output    io.Writer
	fields    map[string]interface{}
	mu        sync.Mutex
	requestID string
	source    string
	user      string
	store     *LogStore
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

	return &logger{
		level:  ParseLevel(cfg.Level),
		format: ParseFormat(cfg.Format),
		output: output,
		fields: make(map[string]interface{}),
	}
}

// NewDefault creates a new Logger with default settings.
func NewDefault() Logger {
	return &logger{
		level:  LevelInfo,
		format: FormatText,
		output: os.Stdout,
		fields: make(map[string]interface{}),
	}
}

// NewNop creates a no-op logger that discards all output.
func NewNop() Logger {
	return &nopLogger{}
}

// Debug logs a debug message.
func (l *logger) Debug(msg string, keysAndValues ...interface{}) {
	l.log(LevelDebug, msg, keysAndValues...)
}

// Info logs an info message.
func (l *logger) Info(msg string, keysAndValues ...interface{}) {
	l.log(LevelInfo, msg, keysAndValues...)
}

// Warn logs a warning message.
func (l *logger) Warn(msg string, keysAndValues ...interface{}) {
	l.log(LevelWarn, msg, keysAndValues...)
}

// Error logs an error message.
func (l *logger) Error(msg string, keysAndValues ...interface{}) {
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
func (l *logger) WithFields(keysAndValues ...interface{}) Logger {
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
	l.mu.Lock()
	defer l.mu.Unlock()
	l.level = level
}

// SetFormat changes the log format at runtime.
func (l *logger) SetFormat(format Format) {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.format = format
}

// SetOutput changes the log output at runtime.
func (l *logger) SetOutput(output io.Writer) {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.output = output
}

// GetLevel returns the current log level.
func (l *logger) GetLevel() Level {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.level
}

// GetFormat returns the current log format.
func (l *logger) GetFormat() Format {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.format
}

// SetStore sets the log store for persistent logging.
func (l *logger) SetStore(store *LogStore) {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.store = store
}

// GetStore returns the log store.
func (l *logger) GetStore() *LogStore {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.store
}

// CloseStore closes the log store if it exists.
func (l *logger) CloseStore() error {
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.store != nil {
		err := l.store.Close()
		l.store = nil
		return err
	}
	return nil
}

// clone creates a copy of the logger.
func (l *logger) clone() *logger {
	newFields := make(map[string]interface{}, len(l.fields))
	for k, v := range l.fields {
		newFields[k] = v
	}
	return &logger{
		level:     l.level,
		format:    l.format,
		output:    l.output,
		fields:    newFields,
		requestID: l.requestID,
		source:    l.source,
		user:      l.user,
		store:     l.store,
	}
}

// log writes a log entry.
func (l *logger) log(level Level, msg string, keysAndValues ...interface{}) {
	l.mu.Lock()
	defer l.mu.Unlock()

	if level < l.level {
		return
	}

	// Build the log entry
	entry := make(map[string]any)
	entry["ts"] = time.Now().UTC().Format(time.RFC3339)
	entry["level"] = level.String()
	entry["msg"] = msg

	// Add request ID if present
	if l.requestID != "" {
		entry["request_id"] = l.requestID
	}

	// Add base fields
	maps.Copy(entry, l.fields)

	// Add key-value pairs
	for i := 0; i < len(keysAndValues)-1; i += 2 {
		if key, ok := keysAndValues[i].(string); ok {
			entry[key] = fieldValue(keysAndValues[i+1])
		}
	}

	l.emit(entry)

	if err := l.persist(level, msg, entry); err != nil {
		l.emit(map[string]any{
			"ts":    entry["ts"],
			"level": LevelError.String(),
			"msg":   "log store write failed",
			"error": err.Error(),
		})
	}
}

// persist writes the entry to the log store when one is set.
func (l *logger) persist(level Level, msg string, entry map[string]any) error {
	if l.store == nil {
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
	return l.store.Write(level.String(), msg, l.source, l.user, l.requestID, fields)
}

// emit formats the entry and writes it to the log output.
func (l *logger) emit(entry map[string]any) {
	line := ""
	if l.format == FormatJSON {
		data, err := json.Marshal(entry)
		if err != nil {
			data = fmt.Appendf(nil, `{"ts":%q,"level":"error","msg":"failed to marshal log entry"}`, entry["ts"])
		}
		line = string(data)
	} else {
		line = l.formatText(entry)
	}

	if _, err := fmt.Fprintln(l.output, line); err != nil {
		reportError("write log line", err)
	}
}

// formatText formats a log entry as text.
func (l *logger) formatText(entry map[string]interface{}) string {
	ts := entry["ts"]
	level := entry["level"]
	msg := entry["msg"]

	result := fmt.Sprintf("%s [%s] %s", ts, level, msg)

	// Add request ID if present
	if reqID, ok := entry["request_id"]; ok {
		result += fmt.Sprintf(" request_id=%v", reqID)
	}

	// Add other fields
	for k, v := range entry {
		if k == "ts" || k == "level" || k == "msg" || k == "request_id" {
			continue
		}
		result += fmt.Sprintf(" %s=%v", k, v)
	}

	return result
}

// nopLogger is a no-op logger that discards all output.
type nopLogger struct{}

func (n *nopLogger) Debug(_ string, _ ...interface{})   {}
func (n *nopLogger) Info(_ string, _ ...interface{})    {}
func (n *nopLogger) Warn(_ string, _ ...interface{})    {}
func (n *nopLogger) Error(_ string, _ ...interface{})   {}
func (n *nopLogger) WithRequestID(_ string) Logger      { return n }
func (n *nopLogger) WithSource(_ string) Logger         { return n }
func (n *nopLogger) WithUser(_ string) Logger           { return n }
func (n *nopLogger) WithFields(_ ...interface{}) Logger { return n }
func (n *nopLogger) SetLevel(_ Level)                   {}
func (n *nopLogger) SetFormat(_ Format)                 {}
func (n *nopLogger) SetOutput(_ io.Writer)              {}
func (n *nopLogger) GetLevel() Level                    { return LevelInfo }
func (n *nopLogger) GetFormat() Format                  { return FormatText }
func (n *nopLogger) SetStore(_ *LogStore)               {}
func (n *nopLogger) GetStore() *LogStore                { return nil }
func (n *nopLogger) CloseStore() error                  { return nil }
