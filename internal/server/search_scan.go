package server

import (
	"time"

	"github.com/KilimcininKorOglu/oba/internal/filter"
	"github.com/KilimcininKorOglu/oba/internal/ldap"
	"github.com/KilimcininKorOglu/oba/internal/storage"
)

// scopeSearcher runs a search over all entries that the backend returns for one
// scope.
type scopeSearcher struct {
	backend   SearchBackend
	evaluator *filter.Evaluator
	scope     storage.Scope
}

func newScopeSearcher(backend SearchBackend, scope storage.Scope) scopeSearcher {
	return scopeSearcher{backend: backend, evaluator: filter.NewEvaluator(nil), scope: scope}
}

// Search returns the entries of the scope that match the filter of the request,
// up to the size and time limits.
func (s *scopeSearcher) Search(req *ldap.SearchRequest, config *SearchConfig) *SearchResult {
	iter := s.backend.SearchByDN(req.BaseObject, s.scope)
	if iter == nil {
		return searchError(ldap.ResultOperationsError, "failed to create search iterator")
	}
	defer iter.Close()

	if err := iter.Error(); err != nil {
		return searchError(ldap.ResultNoSuchObject, "base object not found")
	}
	return s.scan(req, newSearchLimits(req, config), iter)
}

func (s *scopeSearcher) scan(req *ldap.SearchRequest, limits searchLimits, iter storage.Iterator) *SearchResult {
	result := &SearchResult{OperationResult: OperationResult{ResultCode: ldap.ResultSuccess}}
	wanted := toFilter(req.Filter)

	for iter.Next() {
		if code := limits.exceeded(len(result.Entries)); code != ldap.ResultSuccess {
			result.ResultCode = code
			return result
		}
		entry := iter.Entry()
		if entry == nil || !matchesFilter(s.evaluator, wanted, entry) {
			continue
		}
		result.Entries = append(result.Entries, buildSearchEntry(entry, req.Attributes, req.TypesOnly))
	}

	if err := iter.Error(); err != nil {
		result.ResultCode = ldap.ResultOperationsError
		result.DiagnosticMessage = "error during search iteration"
	}
	return result
}

// searchLimits holds the limits of one search. Zero means no limit.
type searchLimits struct {
	size     int
	deadline time.Time
}

func newSearchLimits(req *ldap.SearchRequest, config *SearchConfig) searchLimits {
	if config == nil {
		config = &SearchConfig{}
	}
	limits := searchLimits{size: effectiveLimit(req.SizeLimit, config.DefaultSizeLimit, config.MaxSizeLimit)}
	if seconds := effectiveLimit(req.TimeLimit, config.DefaultTimeLimit, config.MaxTimeLimit); seconds > 0 {
		limits.deadline = time.Now().Add(time.Duration(seconds) * time.Second)
	}
	return limits
}

// effectiveLimit returns the limit of the client, or the default when the client
// sets none, but never more than the maximum. Zero means no limit.
func effectiveLimit(requested, fallback, maximum int) int {
	limit := requested
	if limit == 0 {
		limit = fallback
	}
	if maximum > 0 && (limit == 0 || limit > maximum) {
		return maximum
	}
	return limit
}

// exceeded returns the result code of the limit that stops the search before the
// next entry, or success.
func (l searchLimits) exceeded(found int) ldap.ResultCode {
	if l.size > 0 && found >= l.size {
		return ldap.ResultSizeLimitExceeded
	}
	if !l.deadline.IsZero() && time.Now().After(l.deadline) {
		return ldap.ResultTimeLimitExceeded
	}
	return ldap.ResultSuccess
}

func searchError(code ldap.ResultCode, message string) *SearchResult {
	return &SearchResult{OperationResult: OperationResult{ResultCode: code, DiagnosticMessage: message}}
}

// matchesFilter tells if the entry matches. A nil filter matches every entry.
func matchesFilter(evaluator *filter.Evaluator, wanted *filter.Filter, entry *storage.Entry) bool {
	if wanted == nil {
		return true
	}
	candidate := filter.NewEntry(entry.DN)
	for name, values := range entry.Attributes {
		candidate.Attributes[name] = values
	}
	return evaluator.Evaluate(wanted, candidate)
}

// toFilter converts the filter of a request. The filter types have the numbers
// of the tags in RFC 4511. A type that the evaluator does not know matches no
// entry.
func toFilter(sf *ldap.SearchFilter) *filter.Filter {
	if sf == nil {
		return nil
	}
	converted := &filter.Filter{
		Type:      filter.FilterType(sf.Type),
		Attribute: sf.Attribute,
		Value:     sf.Value,
		Child:     toFilter(sf.Child),
	}
	if sf.Substrings != nil {
		converted.Substring = &filter.SubstringFilter{
			Attribute: sf.Attribute,
			Initial:   sf.Substrings.Initial,
			Any:       sf.Substrings.Any,
			Final:     sf.Substrings.Final,
		}
	}
	for _, child := range sf.Children {
		converted.Children = append(converted.Children, toFilter(child))
	}
	return converted
}

// buildSearchEntry builds the result entry with the requested attributes. With
// typesOnly the attributes have no values.
func buildSearchEntry(entry *storage.Entry, requestedAttrs []string, typesOnly bool) *SearchEntry {
	result := &SearchEntry{DN: entry.DN}
	for name, values := range SelectAttributes(entry, requestedAttrs) {
		result.Attributes = append(result.Attributes, ldap.Attribute{
			Type:   name,
			Values: FilterAttributeValues(values, typesOnly),
		})
	}
	return result
}
