package rest

import (
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"

	"github.com/KilimcininKorOglu/oba/internal/filter"
	"github.com/KilimcininKorOglu/oba/internal/ldap"
	"github.com/KilimcininKorOglu/oba/internal/logging"
)

// queryReader reads typed query parameters. It keeps the first error, so a
// handler reads all parameters and then checks once with failed.
type queryReader struct {
	values  url.Values
	code    string
	message string
}

func newQueryReader(r *http.Request) *queryReader {
	return &queryReader{values: r.URL.Query()}
}

func (q *queryReader) fail(code, message string) {
	if q.code == "" {
		q.code, q.message = code, message
	}
}

// failed answers with status 400 when a parameter was wrong.
func (q *queryReader) failed(w http.ResponseWriter) bool {
	if q.code == "" {
		return false
	}
	writeError(w, http.StatusBadRequest, q.code, q.message)
	return true
}

// count reads a number that is not negative. A missing or empty parameter gives
// the fallback.
func (q *queryReader) count(name string, fallback int) int {
	text := q.values.Get(name)
	if text == "" {
		return fallback
	}
	value, err := strconv.ParseInt(text, 10, 32)
	if err != nil || value < 0 {
		q.fail("invalid_parameter", name+" must be a number from 0 to 2147483647")
		return fallback
	}
	return int(value)
}

// timestamp reads an RFC 3339 time. A missing or empty parameter gives the zero
// time.
func (q *queryReader) timestamp(name string) time.Time {
	text := q.values.Get(name)
	if text == "" {
		return time.Time{}
	}
	value, err := time.Parse(time.RFC3339, text)
	if err != nil {
		q.fail("invalid_parameter", name+" must be an RFC 3339 time such as 2026-02-21T00:00:00Z")
	}
	return value
}

// list reads a comma-separated list.
func (q *queryReader) list(name string) []string {
	text := q.values.Get(name)
	if text == "" {
		return nil
	}
	items := strings.Split(text, ",")
	for i := range items {
		items[i] = strings.TrimSpace(items[i])
	}
	return items
}

// searchTarget holds the parameters that both search endpoints take.
type searchTarget struct {
	baseDN     string
	scope      ldap.SearchScope
	scopeName  string
	filter     *filter.Filter
	filterText string
}

var searchScopes = map[string]ldap.SearchScope{
	"base": ldap.ScopeBaseObject,
	"one":  ldap.ScopeSingleLevel,
	"sub":  ldap.ScopeWholeSubtree,
}

func (q *queryReader) searchTarget() searchTarget {
	target := searchTarget{
		baseDN:     q.values.Get("baseDN"),
		scopeName:  q.values.Get("scope"),
		filterText: q.values.Get("filter"),
	}
	if target.baseDN == "" {
		q.fail("missing_base_dn", "baseDN is required")
	}

	if target.scopeName == "" {
		target.scopeName = "sub"
	}
	scope, known := searchScopes[target.scopeName]
	if !known {
		q.fail("invalid_scope", "scope must be base, one, or sub")
	}
	target.scope = scope

	if target.filterText == "" {
		target.filterText = "*" // The audit log shows a search without filter this way.
		return target
	}
	parsed, err := filter.Parse(target.filterText)
	if err != nil {
		q.fail("invalid_filter", "invalid filter syntax: "+err.Error())
	}
	target.filter = parsed
	return target
}

// logOptions reads the parameters that select log entries.
func (q *queryReader) logOptions() logging.QueryOptions {
	return logging.QueryOptions{
		Level:     q.values.Get("level"),
		Source:    q.values.Get("source"),
		User:      q.values.Get("user"),
		RequestID: q.values.Get("request_id"),
		Search:    q.values.Get("search"),
		StartTime: q.timestamp("start_time"),
		EndTime:   q.timestamp("end_time"),
	}
}
