package backend

import (
	"context"
	"errors"

	"github.com/KilimcininKorOglu/oba/internal/acl"
	"github.com/KilimcininKorOglu/oba/internal/filter"
	"github.com/KilimcininKorOglu/oba/internal/schema"
	"github.com/KilimcininKorOglu/oba/internal/storage"
)

// Alias errors (RFC 4511, appendix A).
var (
	// ErrAliasTarget is returned when an alias names no entry that the user may
	// find.
	ErrAliasTarget = errors.New("backend: the alias names no entry")
	// ErrAliasAccess is returned when the user may not read where an alias points.
	ErrAliasAccess = errors.New("backend: the alias cannot be followed")
	// ErrAliasLoop is returned for aliases that lead to each other.
	ErrAliasLoop = errors.New("backend: the aliases do not end")
	// ErrAliasParent is returned for a new entry below an alias.
	ErrAliasParent = errors.New("backend: an alias has no entries below it")
)

const (
	aliasTarget = "aliasedobjectname"

	// maxAliasSteps is how many aliases can lead to an entry. More are a loop.
	maxAliasSteps = 32
)

// AliasError tells which alias has the problem. The user may find this alias.
type AliasError struct {
	DN  string
	err error
}

func (e *AliasError) Error() string { return e.err.Error() + ": " + e.DN }

// Unwrap returns the kind of the problem.
func (e *AliasError) Unwrap() error { return e.err }

// SearchBase is the base of a search.
type SearchBase struct {
	DN     string
	alias  string // The last alias in the name that the client gave, or ""
	target string // The entry that this alias names
}

// FollowBase replaces the aliases in the name of a search base (RFC 4512, 2.6). It
// does not tell if the entry exists.
func (s *Session) FollowBase(dn string) (SearchBase, error) {
	name, err := s.backend.ParseDN(dn)
	if err != nil {
		return SearchBase{}, err
	}
	var base SearchBase
	err = s.backend.view(func(txn any) error {
		var err error
		_, base, err = s.follow(txn, name)
		return err
	})
	return base, err
}

// MissingBase returns the error for a base that the user cannot find.
func (s *Session) MissingBase(base SearchBase) error {
	if base.alias == "" {
		return ErrEntryNotFound
	}
	exists, err := s.Exists(base.target)
	if err != nil {
		return err
	}
	if exists {
		return ErrEntryNotFound
	}
	return &AliasError{DN: base.alias, err: ErrAliasTarget}
}

// follow returns the name without its aliases.
func (s *Session) follow(txn any, name schema.DN) (schema.DN, SearchBase, error) {
	base := SearchBase{DN: name.String()}
	for range maxAliasSteps {
		entry, below, err := s.backend.nearest(txn, name)
		if err != nil || !s.isVisibleAlias(entry) {
			return name, base, err
		}
		target, err := s.targetOf(entry)
		if err != nil {
			return schema.DN{}, SearchBase{}, err
		}
		name = name.Lowest(below).Below(target)
		base = SearchBase{DN: name.String(), alias: entry.DN, target: target.String()}
	}
	return schema.DN{}, SearchBase{}, &AliasError{DN: base.alias, err: ErrAliasLoop}
}

// isVisibleAlias tells if the entry is an alias that the user may find.
func (s *Session) isVisibleAlias(entry *storage.Entry) bool {
	return entry != nil && s.backend.attributeTypes().IsAlias(entry.Attributes) && s.access(entry.Key).Allows(acl.Search)
}

// targetOf returns the name in an alias.
func (s *Session) targetOf(alias *storage.Entry) (schema.DN, error) {
	values := alias.Attributes[aliasTarget]
	if len(values) == 0 || !s.access(alias.Key).AllowsAttribute(acl.Read, s.backend.ruleNames(aliasTarget)...) {
		return schema.DN{}, &AliasError{DN: alias.DN, err: ErrAliasAccess}
	}
	target, err := s.backend.ParseDN(string(values[0]))
	if err != nil || target.Depth() == 0 { // The root of the tree is no entry.
		return schema.DN{}, &AliasError{DN: alias.DN, err: ErrAliasTarget}
	}
	return target, nil
}

// nearest returns the entry with the name, or else the nearest one above it, and
// how many levels the name is below it. It returns nil when there is none.
func (b *ObaBackend) nearest(txn any, name schema.DN) (*storage.Entry, int, error) {
	for below := range name.Depth() {
		entry, err := b.getStoredIn(txn, name.Above(below).Key())
		if !errors.Is(err, ErrEntryNotFound) {
			return entry, below, err
		}
	}
	return nil, 0, nil
}

// region is a part of the directory that a search reads.
type region struct {
	base  schema.DN
	scope storage.Scope
}

// regions are the parts of the directory that belong to one search.
type regions struct {
	list  []region
	bases map[schema.Key]bool // The bases whose own entry is in the search
}

func newRegions(base schema.DN, scope storage.Scope) *regions {
	r := &regions{bases: make(map[schema.Key]bool)}
	r.add(base, scope)
	return r
}

func (r *regions) add(base schema.DN, scope storage.Scope) {
	r.list = append(r.list, region{base: base, scope: scope})
	if scope != storage.ScopeOneLevel {
		r.bases[base.Key()] = true
	}
}

// holds tells if a region has the entry with this name.
func (r *regions) holds(name schema.DN) bool {
	if first := r.list[0]; first.scope == storage.ScopeOneLevel {
		return r.bases[name.Key()] || name.Above(1).Key() == first.base.Key()
	}
	return r.bases[name.Key()] || r.isBelow(name)
}

// isBelow tells if the name is below the base of a region.
func (r *regions) isBelow(name schema.DN) bool {
	for above := 1; above <= name.Depth(); above++ {
		if r.bases[name.Above(above).Key()] {
			return true
		}
	}
	return false
}

// separate returns the regions without those inside another one.
func (r *regions) separate() []region {
	if r.list[0].scope != storage.ScopeSubtree {
		return r.list
	}
	var separate []region
	for _, part := range r.list {
		if !r.isBelow(part.base) {
			separate = append(separate, part)
		}
	}
	return separate
}

// scanRegions calls visit for the entries of the search, as scan does. When the
// request follows aliases, the target of an alias takes its place.
func (s *Session) scanRegions(ctx context.Context, limit timeLimit, base schema.DN, req *SearchRequest, visit func(*storage.Entry) error) error {
	visitTarget := func(stored *storage.Entry) error {
		if stored.Key != base.Key() && s.isVisibleAlias(stored) {
			return limit.check(ctx)
		}
		return visit(stored)
	}
	if !req.followsAliases() {
		visitTarget = visit
	}
	return s.backend.view(func(txn any) error {
		parts, err := s.regions(ctx, txn, limit, base, req)
		if err != nil {
			return err
		}
		for _, part := range parts {
			if err := s.backend.scanShown(txn, part.base, part.scope, req.Filter, visitTarget); err != nil {
				return err
			}
		}
		return nil
	})
}

// regions returns the scope of the search, and the targets of the aliases in it
// when the request follows them (RFC 4511, 4.5.1.3). No two regions have a common
// entry.
func (s *Session) regions(ctx context.Context, txn any, limit timeLimit, base schema.DN, req *SearchRequest) ([]region, error) {
	found := newRegions(base, req.Scope)
	if !req.followsAliases() {
		return found.list, nil
	}
	scope := storage.ScopeSubtree
	if req.Scope == storage.ScopeOneLevel {
		scope = storage.ScopeBase
	}
	for i := 0; i < len(found.list); i++ {
		targets, err := s.aliasTargets(ctx, txn, limit, found.list[i])
		if err != nil {
			return nil, err
		}
		for _, target := range targets {
			if !found.holds(target) {
				found.add(target, scope)
			}
		}
	}
	return found.separate(), nil
}

// aliasTargets returns the names behind the aliases below the base of a region. It
// leaves out an alias that leads nowhere.
func (s *Session) aliasTargets(ctx context.Context, txn any, limit timeLimit, in region) ([]schema.DN, error) {
	aliases, err := s.aliasesIn(ctx, txn, limit, in)
	if err != nil {
		return nil, err
	}
	var targets []schema.DN
	for _, alias := range aliases {
		if err := limit.check(ctx); err != nil {
			return nil, err
		}
		name, err := s.backend.ParseDN(alias)
		if err != nil {
			return nil, err
		}
		target, _, err := s.follow(txn, name)
		if _, leadsNowhere := errors.AsType[*AliasError](err); leadsNowhere {
			continue
		}
		if err != nil {
			return nil, err
		}
		targets = append(targets, target)
	}
	return targets, nil
}

func (s *Session) aliasesIn(ctx context.Context, txn any, limit timeLimit, in region) ([]string, error) {
	if in.scope == storage.ScopeBase {
		return nil, nil
	}
	var aliases []string
	wanted := filter.NewEqualityFilter(attrObjectClass, []byte(schema.AliasClass))
	err := s.backend.scanIn(txn, in.base, in.scope, wanted, func(stored *storage.Entry) error {
		if stored.Key != in.base.Key() && s.isVisibleAlias(stored) {
			aliases = append(aliases, stored.DN)
		}
		return limit.check(ctx)
	})
	return aliases, err
}
