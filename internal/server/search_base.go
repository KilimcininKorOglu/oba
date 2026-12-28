// Package server provides the LDAP server implementation.
package server

import (
	"github.com/KilimcininKorOglu/oba/internal/filter"
	"github.com/KilimcininKorOglu/oba/internal/ldap"
)

// BaseSearcher handles base scope search operations.
// Base scope search returns only the entry specified by the base DN.
type BaseSearcher struct {
	backend   Backend
	evaluator *filter.Evaluator
}

// NewBaseSearcher creates a new BaseSearcher with the given backend.
func NewBaseSearcher(backend Backend) *BaseSearcher {
	return &BaseSearcher{
		backend:   backend,
		evaluator: filter.NewEvaluator(nil),
	}
}

// Search returns the base entry when it matches the filter of the request.
func (s *BaseSearcher) Search(req *ldap.SearchRequest) *SearchResult {
	entry, err := s.backend.GetEntry(req.BaseObject)
	if err != nil {
		return searchError(ldap.ResultOperationsError, "internal error during search")
	}
	if entry == nil {
		return searchError(ldap.ResultNoSuchObject, "")
	}

	result := &SearchResult{OperationResult: OperationResult{ResultCode: ldap.ResultSuccess}}
	if matchesFilter(s.evaluator, toFilter(req.Filter), entry) {
		result.Entries = []*SearchEntry{buildSearchEntry(entry, req.Attributes, req.TypesOnly)}
	}
	return result
}
