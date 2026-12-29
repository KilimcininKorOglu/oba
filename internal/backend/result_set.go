package backend

import (
	"context"
	"errors"

	"github.com/KilimcininKorOglu/oba/internal/filter"
	"github.com/KilimcininKorOglu/oba/internal/schema"
)

// ResultSet is the result of a search that a client reads in parts. It holds the
// keys of the entries and not the entries, so it needs little memory, and each
// part shows what the user may read at that time.
type ResultSet struct {
	request SearchRequest
	size    int
	keys    []schema.Key // Not read yet
	limited bool         // There are more entries than the size limit.
}

// Find is Search for a result that the client reads in parts. The size limit
// holds for all parts together, and the time limit for each one.
func (s *Session) Find(ctx context.Context, req SearchRequest) (*ResultSet, error) {
	found := &ResultSet{request: req}
	err := s.search(ctx, req, func(key schema.Key, _ *Entry) { found.keys = append(found.keys, key) })
	if errors.Is(err, ErrSizeLimitExceeded) {
		found.limited, err = true, nil
	}
	found.size = len(found.keys)
	return found, err
}

// Size returns how many entries the search found.
func (r *ResultSet) Size() int { return r.size }

// Next returns the next entries, at most size of them, and tells if there can be
// more. It leaves out an entry that was deleted or changed since the search, so
// that the user would not find it now. Session is a new one of the same user.
func (r *ResultSet) Next(ctx context.Context, session *Session, size int) ([]*Entry, bool, error) {
	limit := startTimeLimit(r.request.TimeLimit)
	evaluator := filter.NewEvaluator(session.backend.attributeTypes())
	var entries []*Entry
	for ; len(r.keys) > 0 && len(entries) < size; r.keys = r.keys[1:] {
		if err := limit.check(ctx); err != nil {
			return entries, false, err
		}
		stored, err := session.backend.getShown(r.keys[0])
		if errors.Is(err, ErrEntryNotFound) {
			continue
		}
		if err != nil {
			return entries, false, err
		}
		if entry := session.show(stored, r.request.Filter, evaluator); entry != nil {
			entries = append(entries, entry)
		}
	}
	if len(r.keys) == 0 && r.limited {
		return entries, false, ErrSizeLimitExceeded
	}
	return entries, len(r.keys) > 0, nil
}
