// Package server provides the LDAP server implementation.
package server

import "github.com/KilimcininKorOglu/oba/internal/storage"

// SubtreeSearcher handles subtree scope search operations.
// Subtree scope search returns the base entry and all its descendants.
type SubtreeSearcher struct {
	scopeSearcher
}

// NewSubtreeSearcher creates a new SubtreeSearcher with the given backend.
func NewSubtreeSearcher(backend SearchBackend) *SubtreeSearcher {
	return &SubtreeSearcher{newScopeSearcher(backend, storage.ScopeSubtree)}
}
