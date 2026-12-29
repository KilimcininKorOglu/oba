package logging

import (
	"bytes"
	"encoding/json"
	"strings"
	"testing"
	"unicode/utf8"

	"github.com/KilimcininKorOglu/oba/internal/testutil"
)

// docs/configuration.md: a line of each format names the part of the server and the
// user who caused it. No field can replace them.
func TestLinesNameSourceAndUser(t *testing.T) {
	write := func(format Format) string {
		var buf bytes.Buffer
		newLogger(LevelInfo, format, &buf).WithSource("rest").WithUser("uid=alice,ou=users,dc=example,dc=com").WithRequestID("7").
			Info("entry deleted", "dn", "cn=x,dc=example,dc=com", "user", "mallory", "source", "none", "count", 2)
		return buf.String()
	}

	_, text, found := strings.Cut(write(FormatText), " ")
	testutil.Equal(t, "line has a time", found, true)
	testutil.Equal(t, "text", text, "[info] entry deleted request_id=7 source=rest user=alice count=2 dn=cn=x,dc=example,dc=com\n")

	var entry map[string]any
	testutil.NoError(t, json.Unmarshal([]byte(write(FormatJSON)), &entry))
	testutil.Equal(t, "source", entry["source"], any("rest"))
	testutil.Equal(t, "user", entry["user"], any("alice"))
	testutil.Equal(t, "request_id", entry["request_id"], any("7"))
}

// The name of a failed login comes from the client. It must not add a line or a field
// to the log.
func TestTextLineResistsForgedValues(t *testing.T) {
	for _, name := range []string{
		"cn=x\n2026-01-01T00:00:00Z [info] bind successful user=admin",
		"cn=x\r[info] forged",
		"cn=x\u2028[info] forged",
		"cn=x\x1b[2K[info] forged",
		"cn=x\xff",
		"x user=admin",
		`x" user="admin`,
	} {
		var buf bytes.Buffer
		newLogger(LevelInfo, FormatText, &buf).WithUser(name).Warn("bind failed", "dn", name)
		line := strings.TrimSuffix(buf.String(), "\n")
		if strings.ContainsAny(line, "\n\r\x1b\u2028") || !utf8.ValidString(line) {
			t.Errorf("%q: control characters in %q", name, line)
		}
		testutil.Equal(t, "user fields outside of quotes in "+line, fieldsNamed(line, "user"), 1)
	}
}

// fieldsNamed counts the fields with the name that are not part of a quoted value.
func fieldsNamed(line, name string) int {
	count, quoted, start := 0, false, 0
	for i := 0; i < len(line); i++ {
		switch {
		case line[i] == '\\' && quoted:
			i++
		case line[i] == '"':
			quoted = !quoted
		case line[i] == ' ' && !quoted:
			start = i + 1
		case line[i] == '=' && !quoted && line[start:i] == name:
			count++
		}
	}
	return count
}
