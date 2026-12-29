package backend

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/base64"
	"errors"
	"time"

	"github.com/KilimcininKorOglu/oba/internal/acl"
	"github.com/KilimcininKorOglu/oba/internal/filter"
	"github.com/KilimcininKorOglu/oba/internal/replica"
	"github.com/KilimcininKorOglu/oba/internal/schema"
	"github.com/KilimcininKorOglu/oba/internal/storage"
	"github.com/KilimcininKorOglu/oba/internal/wire"
)

// Errors of SyncContent.
var (
	// ErrRefreshRequired is returned when the server cannot tell what changed. A
	// cookie in the answer is still good for another request.
	ErrRefreshRequired = errors.New("backend: the copy needs a refresh")
	// ErrBehind is returned when this server does not have the changes that the
	// client already knows.
	ErrBehind = errors.New("backend: the server is behind the copy")
	// ErrNoSyncBase is returned for an entry that only the server makes.
	ErrNoSyncBase = errors.New("backend: the entry has no entryUUID")
)

const (
	syncCookieVersion = 1
	syncWait          = 10 * time.Second // For changes that this server does not have yet
	syncRetry         = 20 * time.Millisecond
)

// SyncRequest selects the content of which a client keeps a copy (RFC 4533).
type SyncRequest struct {
	Scope     storage.Scope
	Filter    *filter.Filter
	SizeLimit int           // For the first answer
	TimeLimit time.Duration // For the first answer
	Follow    bool          // The client waits for later changes.
	Reload    bool          // The client takes the whole content when its cookie is of no use.
	Options   []byte        // Everything of the request that decides about the content
}

// SyncEntry is an entry or a reference of the content.
type SyncEntry struct {
	ID         replica.UUID
	Entry      *Entry   // Nil for a reference
	References []string // The URIs of a reference
	Known      bool     // It was in the content before. Only later answers tell this.
}

// SyncChanges bring the copy of a client to the state of the cookie.
type SyncChanges struct {
	Changed []SyncEntry
	Same    []replica.UUID // Entries of the content that did not change
	Gone    []replica.UUID // Entries that are not in the content any more
	// Deletes tells that Gone is complete. Otherwise the client has to remove each
	// entry that is neither in Changed nor in Same.
	Deletes bool
	Cookie  []byte
}

// IsEmpty tells if the answer names no entry.
func (c *SyncChanges) IsEmpty() bool { return len(c.Changed)+len(c.Same)+len(c.Gone) == 0 }

// SyncContent finds what changed for one client. See "Copies of the Directory" in
// docs/ldap-design.md.
type SyncContent struct {
	request SyncRequest
	cookie  []byte
	started bool                  // The client has the first answer.
	members map[replica.UUID]bool // The content after the last answer, to follow it
}

// NewSyncContent returns the content for a client with this cookie, or with none.
func NewSyncContent(request SyncRequest, cookie []byte) *SyncContent {
	return &SyncContent{request: request, cookie: cookie}
}

// syncCookie names a state of the content.
type syncCookie struct {
	origin   replica.RequestID
	position uint64
	content  []byte // A hash of what decides about the content
}

// cookieText makes a cookie text without a slash, so that it can be an argument of
// a command such as ldapsearch.
var cookieText = base64.RawURLEncoding.Strict()

func (c syncCookie) encode() []byte {
	w := &wire.Writer{}
	w.Byte(syncCookieVersion)
	w.Bytes(c.origin[:])
	w.Uint(c.position)
	w.Bytes(c.content)
	return cookieText.AppendEncode(nil, w.Data())
}

// decodeSyncCookie returns false for a cookie that this server does not know.
func decodeSyncCookie(text []byte) (cookie syncCookie, valid bool) {
	data, err := cookieText.AppendDecode(nil, text)
	if err != nil {
		return cookie, false
	}
	r := wire.NewReader(data)
	version := r.Byte()
	valid = copy(cookie.origin[:], r.Bytes()) == len(cookie.origin)
	cookie.position, cookie.content = r.Uint(), r.Bytes()
	return cookie, r.Done() == nil && valid && version == syncCookieVersion
}

// Next returns what changed below base after the last answer. The session must be
// new, because only As looks at the state of the account.
func (c *SyncContent) Next(ctx context.Context, s *Session, base string) (*SyncChanges, error) {
	if s.closed { // The copy must not become empty because of this.
		return nil, ErrInsufficientAccess
	}
	name, err := s.backend.ParseDN(base)
	if err != nil {
		return nil, err
	}
	if name.Key() == SubschemaDN {
		return nil, ErrNoSyncBase
	}
	content, err := c.hash(s, name)
	if err != nil {
		return nil, err
	}
	changes, err := c.read(ctx, s, name, content)
	if err != nil {
		return changes, err
	}
	// New rules or definitions can have come while the server read the entries.
	after, err := c.hash(s, name)
	if err != nil {
		return nil, err
	}
	if !bytes.Equal(content, after) {
		return nil, ErrRefreshRequired
	}
	c.keep(changes)
	return changes, nil
}

// hash returns a hash of everything but the entries that decides about the content.
func (c *SyncContent) hash(s *Session, base schema.DN) ([]byte, error) {
	definitions, _, err := s.backend.store.Value(replica.SchemaName)
	if err != nil {
		return nil, err
	}
	w := &wire.Writer{}
	w.String(schema.Default().Modified())
	w.Bytes(definitions)
	if s.backend.accessPolicy != nil {
		w.String(s.backend.accessPolicy.Text())
	}
	w.Bool(s.root)
	w.String(string(s.user))
	w.Bool(s.refer)
	w.String(string(base.Key()))
	w.Count(int(c.request.Scope))
	w.Bytes(c.request.Options)
	sum := sha256.Sum256(w.Data())
	return sum[:], nil
}

// read waits until the server has the state of the cookie, and then reads the
// changes in one snapshot.
func (c *SyncContent) read(ctx context.Context, s *Session, base schema.DN, content []byte) (*SyncChanges, error) {
	var limit timeLimit
	wait := syncWait
	if !c.started && c.request.TimeLimit > 0 {
		limit = startTimeLimit(c.request.TimeLimit)
		wait = min(wait, c.request.TimeLimit)
	}
	for end := time.Now().Add(wait); ; {
		var changes *SyncChanges
		err := s.backend.store.ReadHistory(func(tx any, history replica.History) error {
			var err error
			changes, err = c.compare(ctx, s.within(tx), base, limit, history, content)
			return err
		})
		if !errors.Is(err, ErrBehind) || time.Now().After(end) {
			return changes, err
		}
		select {
		case <-ctx.Done():
			return nil, ctx.Err()
		case <-time.After(syncRetry):
		}
	}
}

// within returns the session with a view of the directory through a transaction.
func (s *Session) within(tx any) *Session {
	reading := *s
	reading.backend = &ObaBackend{shared: s.backend.shared, txn: tx}
	return &reading
}

func (c *SyncContent) compare(ctx context.Context, s *Session, base schema.DN, limit timeLimit, history replica.History, content []byte) (*SyncChanges, error) {
	if base.Depth() > 0 {
		if _, err := s.backend.getStored(base.Key()); err != nil {
			return nil, err
		}
	}
	view := &syncView{ctx: ctx, session: s, base: base, limit: limit, request: c.request, evaluator: filter.NewEvaluator(s.backend.attributeTypes())}
	if c.started {
		view.request.SizeLimit = 0
	}
	from, known, err := c.position(history, content)
	if err != nil {
		return nil, err
	}
	changes, err := c.changes(view, history, from, known)
	if err == nil {
		changes.Cookie = syncCookie{origin: history.Origin, position: history.Position, content: content}.encode()
	}
	return changes, err
}

// changes returns the changes after a position. To follow the content it also has to
// know which entries are in it.
func (c *SyncContent) changes(view *syncView, history replica.History, from uint64, known bool) (*SyncChanges, error) {
	list, complete := history.Since(from)
	if !known || !complete {
		if c.started { // This client was too slow. It can ask again with its cookie.
			return &SyncChanges{Cookie: c.cookie}, ErrRefreshRequired
		}
		return view.all(from, known)
	}
	changes, err := view.difference(list, c.members)
	if err == nil && c.request.Follow && !c.started {
		c.members, err = view.members()
	}
	return changes, err
}

// position returns the position of the cookie, or false when the client needs the
// whole content.
func (c *SyncContent) position(history replica.History, content []byte) (from uint64, known bool, err error) {
	if len(c.cookie) == 0 {
		return 0, false, nil
	}
	cookie, valid := decodeSyncCookie(c.cookie)
	if !valid || cookie.origin != history.Origin || !bytes.Equal(cookie.content, content) {
		if c.request.Reload && !c.started {
			return 0, false, nil
		}
		return 0, false, ErrRefreshRequired
	}
	if cookie.position > history.Position {
		return 0, false, ErrBehind
	}
	return cookie.position, true, nil
}

// keep notes what the client has after an answer.
func (c *SyncContent) keep(changes *SyncChanges) {
	c.cookie, c.started = changes.Cookie, true
	if !c.request.Follow {
		return
	}
	if c.members == nil {
		c.members = make(map[replica.UUID]bool)
	}
	for _, entry := range changes.Changed {
		c.members[entry.ID] = true
	}
	for _, id := range changes.Same {
		c.members[id] = true
	}
	for _, id := range changes.Gone {
		delete(c.members, id)
	}
}

// syncView reads the content in one snapshot.
type syncView struct {
	ctx       context.Context
	session   *Session
	base      schema.DN
	limit     timeLimit
	request   SyncRequest
	evaluator *filter.Evaluator
}

// item returns the entry as a part of the content, or false when it is none. Below
// tells that the entry is below a referral.
func (v *syncView) item(stored *storage.Entry, below bool) (item SyncEntry, found bool, err error) {
	id, valid := replica.EntryUUID(stored)
	if !valid || below {
		return item, false, nil
	}
	item.ID = id
	s := v.session
	if !s.refer || !s.backend.attributeTypes().IsReferral(stored.Attributes) {
		item.Entry = s.show(stored, v.request.Filter, v.evaluator)
		return item, item.Entry != nil, nil
	}
	if !s.canRefer(stored) {
		return item, false, nil
	}
	name, err := s.backend.ParseDN(stored.DN)
	if err != nil {
		return item, false, err
	}
	word := "sub"
	if v.request.Scope == storage.ScopeOneLevel {
		word = "base"
	}
	item.References = referTo(stored, name).URIs(word)
	return item, true, nil
}

// scan calls visit for each part of the content.
func (v *syncView) scan(visit func(*storage.Entry, SyncEntry) error) error {
	s := v.session
	search := SearchRequest{Scope: v.request.Scope}
	return s.backend.view(func(txn any) error {
		found, err := s.regions(v.ctx, txn, v.limit, v.base, &search)
		if err != nil {
			return err
		}
		show := func(stored *storage.Entry) error {
			if err := v.limit.check(v.ctx); err != nil {
				return err
			}
			item, shown, err := v.item(stored, found.isCut(stored.Key.Parent()))
			if err != nil || !shown {
				return err
			}
			return visit(stored, item)
		}
		// The filter decides about entries, but not about references.
		for _, referral := range found.cut {
			if err := show(referral); err != nil {
				return err
			}
		}
		return s.backend.scanIn(txn, v.base, v.request.Scope, v.request.Filter, func(stored *storage.Entry) error {
			if found.cut[stored.Key] != nil {
				return v.limit.check(v.ctx)
			}
			return show(stored)
		})
	})
}

// add adds an entry to the answer up to the size limit.
func (v *syncView) add(changes *SyncChanges, item SyncEntry) error {
	if v.request.SizeLimit > 0 && len(changes.Changed) == v.request.SizeLimit {
		return ErrSizeLimitExceeded
	}
	changes.Changed = append(changes.Changed, item)
	return nil
}

// all returns the whole content. A client with a known position gets only the IDs of
// the entries that did not change after it.
func (v *syncView) all(from uint64, known bool) (*SyncChanges, error) {
	changes := &SyncChanges{}
	err := v.scan(func(stored *storage.Entry, item SyncEntry) error {
		index, err := replica.ChangeIndex(stored)
		if err != nil {
			return err
		}
		if known && index <= from {
			changes.Same = append(changes.Same, item.ID)
			return nil
		}
		return v.add(changes, item)
	})
	return changes, err
}

func (v *syncView) members() (map[replica.UUID]bool, error) {
	members := make(map[replica.UUID]bool)
	err := v.scan(func(_ *storage.Entry, item SyncEntry) error {
		members[item.ID] = true
		return nil
	})
	return members, err
}

// difference returns the result of the changes in the list. Members is the content
// before them, or nil when the server does not know it.
func (v *syncView) difference(list []replica.ChangedEntry, members map[replica.UUID]bool) (*SyncChanges, error) {
	keys := make(map[replica.UUID][]schema.Key)
	var order []replica.UUID
	for _, change := range list {
		if keys[change.ID] == nil {
			order = append(order, change.ID)
		}
		keys[change.ID] = append(keys[change.ID], change.Before, change.After)
	}
	changes := &SyncChanges{Deletes: true}
	for _, id := range order {
		if err := v.limit.check(v.ctx); err != nil {
			return changes, err
		}
		names := keys[id]
		item, found, err := v.current(names[len(names)-1])
		if err == nil && found {
			item.Known = members[id]
			err = v.add(changes, item)
		} else if err == nil {
			err = v.addGone(changes, id, names, members)
		}
		if err != nil {
			return changes, err
		}
	}
	return changes, nil
}

// current returns the entry with the key if it is in the content.
func (v *syncView) current(key schema.Key) (item SyncEntry, found bool, err error) {
	if !v.holds(key) {
		return item, false, nil
	}
	stored, err := v.session.backend.getStored(key)
	if errors.Is(err, ErrEntryNotFound) {
		return item, false, nil
	}
	if err != nil {
		return item, false, err
	}
	below, err := v.isBelowReferral(key)
	if err != nil {
		return item, false, err
	}
	return v.item(stored, below)
}

// holds tells if the key is in the scope. No entry has the empty key.
func (v *syncView) holds(key schema.Key) bool {
	base := v.base.Key()
	switch {
	case key == "":
		return false
	case v.request.Scope == storage.ScopeBase:
		return key == base
	case v.request.Scope == storage.ScopeOneLevel:
		return key.Parent() == base
	}
	return base == "" || key.IsWithin(base)
}

func (v *syncView) isBelowReferral(key schema.Key) (bool, error) {
	if !v.session.refer {
		return false, nil
	}
	return v.session.backend.isElsewhere(key.Parent())
}

// addGone adds the ID of an entry that is not in the content. Without the old
// content it adds the entry when the user could have found it under one of its names.
func (v *syncView) addGone(changes *SyncChanges, id replica.UUID, names []schema.Key, members map[replica.UUID]bool) error {
	gone := members[id]
	for i := 0; members == nil && !gone && i < len(names); i++ {
		if !v.holds(names[i]) || !v.session.access(names[i]).Allows(acl.Search) {
			continue
		}
		below, err := v.isBelowReferral(names[i])
		if err != nil {
			return err
		}
		gone = !below
	}
	if gone {
		changes.Gone = append(changes.Gone, id)
	}
	return nil
}
