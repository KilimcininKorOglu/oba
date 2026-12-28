// Package server provides the LDAP server implementation.
package server

import "github.com/KilimcininKorOglu/oba/internal/storage"

// OneLevelSearcher handles one-level scope search operations.
// One-level scope search returns only the immediate children of the base DN.
type OneLevelSearcher struct {
	scopeSearcher
}

// NewOneLevelSearcher creates a new OneLevelSearcher with the given backend.
func NewOneLevelSearcher(backend SearchBackend) *OneLevelSearcher {
	return &OneLevelSearcher{newScopeSearcher(backend, storage.ScopeOneLevel)}
}
