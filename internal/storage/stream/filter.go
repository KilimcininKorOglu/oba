package stream

import (
	"slices"

	"github.com/KilimcininKorOglu/oba/internal/schema"
)

// Scope constants for watch filters.
const (
	ScopeBase     = 0 // Match only the base DN
	ScopeOneLevel = 1 // Match direct children of base DN
	ScopeSubtree  = 2 // Match base DN and all descendants
)

// WatchFilter defines criteria for filtering change events.
type WatchFilter struct {
	// Base is the key of the DN to watch. The empty key matches all entries.
	Base schema.Key
	// Scope determines which entries relative to Base are matched.
	// 0 = base (exact match), 1 = one level, 2 = subtree
	Scope int
	// Operations filters by operation type. Empty slice matches all operations.
	Operations []OperationType
}

// Matches returns true if the event matches the filter criteria.
func (f *WatchFilter) Matches(event *ChangeEvent) bool {
	if event == nil {
		return false
	}

	// Check operation filter
	if len(f.Operations) > 0 && !slices.Contains(f.Operations, event.Operation) {
		return false
	}

	// Check DN filter
	if f.Base == "" {
		return true
	}

	switch f.Scope {
	case ScopeBase:
		return event.Key == f.Base
	case ScopeOneLevel:
		return event.Key.Parent() == f.Base
	case ScopeSubtree:
		return event.Key.IsWithin(f.Base)
	}

	return false
}

// MatchAll returns a filter that matches all events.
func MatchAll() WatchFilter {
	return WatchFilter{}
}

// MatchDN returns a filter that matches events for a specific DN.
func MatchDN(key schema.Key) WatchFilter {
	return WatchFilter{
		Base:  key,
		Scope: ScopeBase,
	}
}

// MatchSubtree returns a filter that matches events under a base DN.
func MatchSubtree(base schema.Key) WatchFilter {
	return WatchFilter{
		Base:  base,
		Scope: ScopeSubtree,
	}
}
