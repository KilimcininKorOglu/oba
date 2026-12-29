package backend

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"maps"
	"slices"
	"time"

	"github.com/KilimcininKorOglu/oba/internal/acl"
	"github.com/KilimcininKorOglu/oba/internal/filter"
	"github.com/KilimcininKorOglu/oba/internal/replica"
	"github.com/KilimcininKorOglu/oba/internal/schema"
	"github.com/KilimcininKorOglu/oba/internal/server"
	"github.com/KilimcininKorOglu/oba/internal/storage"
)

// Session errors.
var (
	// ErrInsufficientAccess is returned when the access rules do not allow an
	// operation. It does not tell if the entry exists.
	ErrInsufficientAccess = errors.New("backend: insufficient access rights")
	// ErrSizeLimitExceeded is returned with the entries found so far.
	ErrSizeLimitExceeded = errors.New("backend: size limit exceeded")
	// ErrTimeLimitExceeded is returned with the entries found so far.
	ErrTimeLimitExceeded = errors.New("backend: time limit exceeded")
)

// AccessPolicy decides what each user may do. *acl.Manager implements it.
type AccessPolicy interface {
	// AccessTo returns the access of a user to an entry, with the names in the
	// rules read by the schema. An empty user is an anonymous one.
	AccessTo(types *schema.Schema, user, target schema.Key) acl.Access
	// Text returns the present rules. Equal rules have the same text.
	Text() string
}

// SetAccessPolicy sets the access policy. Call it before the server answers
// clients. Without a policy only the root account has access.
func (b *ObaBackend) SetAccessPolicy(policy AccessPolicy) {
	b.accessPolicy = policy
}

// Session runs the operations of one client with the rights of its user. Every
// operation that a client asks for goes through a session. The methods of
// ObaBackend itself check no rights and serve only the server's own work.
type Session struct {
	backend *ObaBackend
	bindDN  string // As it was written when the account was added
	user    schema.Key
	root    bool
	closed  bool // The account may not work any more, see CheckAccount.
	refer   bool // See WithReferrals.
	own     bool // The work of a server itself, which needs no rights
	extras  Extras
	copies  Copies

	transaction *Transaction // Collects the changes, see Within. Nil makes them.
}

// As returns the session of the user who logged in as bindDN. An empty DN is an
// anonymous user. The access rules do not limit the root account of the
// configuration, so a wrong rule cannot lock out the administrator. The user of a
// closed account has no rights. Make a new session for each operation, because
// only As looks at the state of the account.
func (b *ObaBackend) As(bindDN string) *Session {
	s := &Session{backend: b, bindDN: bindDN, closed: true}
	name, err := b.ParseDN(bindDN)
	if err != nil {
		return s
	}
	s.bindDN, s.user = name.String(), name.Key()
	if s.root = b.isRootKey(s.user); s.root || s.user == "" {
		s.closed = false
		return s
	}
	if entry, err := b.accountEntry(bindDN); err == nil {
		s.bindDN, s.closed = entry.DN, b.accountClosed(entry) != nil
	}
	return s
}

// access returns what the user may do with an entry.
func (s *Session) access(target schema.Key) acl.Access {
	if s.root {
		return acl.FullAccess()
	}
	if s.closed {
		return acl.Access{}
	}
	// The schema holds no data of the directory, and a client needs it to work with
	// the entries. checkTarget refuses each change of it.
	if s.user != "" && target == SubschemaDN {
		return acl.FullAccess()
	}
	if s.backend.accessPolicy == nil {
		return acl.Access{}
	}
	return s.backend.accessPolicy.AccessTo(s.backend.attributeTypes(), s.user, target)
}

// requireOn is require for the entry dn.
func (s *Session) requireOn(dn string, right acl.Right, attributes ...string) error {
	name, err := s.backend.entryName(dn)
	if err != nil {
		return err
	}
	return s.require(right, name.Key(), attributes...)
}

// require returns ErrInsufficientAccess when the user does not have the right on
// the entry and on each of the attributes.
func (s *Session) require(right acl.Right, target schema.Key, attributes ...string) error {
	access := s.access(target)
	if !access.Allows(right) {
		return ErrInsufficientAccess
	}
	for _, name := range attributes {
		if !access.AllowsAttribute(right, s.backend.ruleNames(name)...) {
			return ErrInsufficientAccess
		}
	}
	return nil
}

// SearchRequest describes a search.
type SearchRequest struct {
	BaseDN string
	Scope  storage.Scope
	Filter *filter.Filter // nil matches every entry

	SizeLimit int           // most entries to return, 0 for no limit
	TimeLimit time.Duration // longest duration, 0 for no limit

	Order *Order // nil for the order of the tree

	// FollowAliases searches the targets of the aliases below the base instead of
	// the aliases. FindBase does this for the base.
	FollowAliases bool

	// Refer gets the URIs of each subtree in the scope that another server holds.
	// Only a session with referrals calls it. It can be nil.
	Refer func(uris []string)
}

// followsAliases tells if the search has aliases to follow. A search of the base
// alone has no entries below it.
func (r *SearchRequest) followsAliases() bool {
	return r.FollowAliases && r.Scope != storage.ScopeBase
}

// Search returns the entries that match the request and that the user may find,
// with the attributes that the user may read. At a limit it returns the entries
// found so far and ErrSizeLimitExceeded or ErrTimeLimitExceeded. The search stops
// with the error of ctx when ctx ends.
func (s *Session) Search(ctx context.Context, req SearchRequest) ([]*Entry, error) {
	var results []*Entry
	err := s.search(ctx, req, func(_ schema.Key, entry *Entry) { results = append(results, entry) })
	return results, err
}

// search calls found for each entry of the result, in the order of the request.
func (s *Session) search(ctx context.Context, req SearchRequest, found func(schema.Key, *Entry)) error {
	if req.Order == nil {
		return s.searchTree(ctx, req, found)
	}

	// The first entries of the order can stand at the end of the tree, so the size
	// limit holds only for the sorted result. The user sees only shown attributes,
	// so the order tells nothing about the others.
	all, limit := req, req.SizeLimit
	all.SizeLimit = 0
	var entries []foundEntry
	err := s.searchTree(ctx, all, func(key schema.Key, entry *Entry) {
		entries = append(entries, foundEntry{key: key, entry: entry, place: req.Order.placeOf(entry)})
	})
	req.Order.sort(entries)
	for i, e := range entries {
		if limit > 0 && i == limit {
			return cmp.Or(err, ErrSizeLimitExceeded)
		}
		found(e.key, e.entry)
	}
	return err
}

// searchTree is search in the order of the tree.
func (s *Session) searchTree(ctx context.Context, req SearchRequest, found func(schema.Key, *Entry)) error {
	base, err := s.backend.ParseDN(req.BaseDN)
	if err != nil {
		return err
	}
	limit := startTimeLimit(req.TimeLimit)
	evaluator := filter.NewEvaluator(s.backend.attributeTypes())
	count := 0
	return s.scanRegions(ctx, limit, base, &req, func(stored *storage.Entry) error {
		if err := limit.check(ctx); err != nil {
			return err
		}
		entry := s.show(stored, req.Filter, evaluator)
		if entry == nil {
			return nil
		}
		if req.SizeLimit > 0 && count == req.SizeLimit {
			return ErrSizeLimitExceeded
		}
		count++
		found(stored.Key, entry)
		return nil
	})
}

// timeLimit is the time when a search has to end, or zero for none.
type timeLimit time.Time

func startTimeLimit(duration time.Duration) timeLimit {
	if duration <= 0 {
		return timeLimit{}
	}
	return timeLimit(time.Now().Add(duration))
}

// check returns the reason to stop a search, or nil.
func (l timeLimit) check(ctx context.Context) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	if end := time.Time(l); !end.IsZero() && time.Now().After(end) {
		return ErrTimeLimitExceeded
	}
	return nil
}

// Get returns the entry dn as the user may see it. An entry that the user may
// not find gives ErrEntryNotFound.
func (s *Session) Get(dn string) (*Entry, error) {
	entries, err := s.Search(context.Background(), SearchRequest{BaseDN: dn, Scope: storage.ScopeBase})
	if err != nil {
		return nil, err
	}
	if len(entries) == 0 {
		return nil, ErrEntryNotFound
	}
	return entries[0], nil
}

// Show returns the part of a stored entry that the user may read, or nil when
// the user may not find the entry or the filter does not match it. The filter
// sees only the attributes that the user may search, so a client cannot guess
// the values of the others. Nobody can search or read a password.
func (s *Session) Show(stored *storage.Entry, f *filter.Filter) *Entry {
	if s.isHiddenPart(stored.Key) {
		return nil
	}
	return s.show(stored, f, filter.NewEvaluator(s.backend.attributeTypes()))
}

func (s *Session) show(stored *storage.Entry, f *filter.Filter, evaluator *filter.Evaluator) *Entry {
	access := s.access(stored.Key)
	if !access.Allows(acl.Search) {
		return nil
	}

	searchable := filter.NewEntry(stored.DN)
	shown := NewEntry(stored.DN)
	add := func(name string, values ...[]byte) {
		ruleNames := s.backend.ruleNames(name)
		if access.AllowsAttribute(acl.Search, ruleNames...) {
			searchable.SetAttribute(name, values...)
		}
		if access.AllowsAttribute(acl.Read, ruleNames...) {
			shown.SetAttribute(name, toStrings(values)...)
		}
	}
	for name, values := range stored.Attributes {
		if !isSecret(name) {
			add(name, values...)
		}
	}
	for name, value := range computedAttributes(stored.DN) {
		add(name, []byte(value))
	}
	if f != nil && !evaluator.Evaluate(f, searchable) {
		return nil
	}
	return shown
}

// CanFind tells if the user may find an entry with this DN.
func (s *Session) CanFind(dn string) bool {
	name, err := s.backend.entryName(dn)
	return err == nil && s.access(name.Key()).Allows(acl.Search) && !s.isHiddenPart(name.Key())
}

// Exists tells if there is an entry dn that the user may find.
func (s *Session) Exists(dn string) (bool, error) {
	name, err := s.backend.entryName(dn)
	if err != nil {
		return false, err
	}
	entry, err := s.find(name.Key())
	return entry != nil, err
}

// find returns an entry, or nil when there is none that the user may find.
func (s *Session) find(key schema.Key) (*storage.Entry, error) {
	if !s.access(key).Allows(acl.Search) || s.isHiddenPart(key) {
		return nil, nil
	}
	entry, err := s.backend.getShown(key)
	if errors.Is(err, ErrEntryNotFound) {
		return nil, nil
	}
	return entry, err
}

// MatchedDN returns the DN of the nearest entry above dn that the user may find,
// or "" when there is none. RFC 4511, 4.1.9: a client gets it with the result
// noSuchObject.
func (s *Session) MatchedDN(dn string) (string, error) {
	name, err := s.backend.ParseDN(dn)
	if err != nil {
		return "", err
	}
	for above := name.Above(1); above.Depth() > 0; above = above.Above(1) {
		if entry, err := s.find(above.Key()); err != nil {
			return "", err
		} else if entry != nil {
			return entry.DN, nil
		}
	}
	return "", nil
}

// Add adds an entry. The user needs the add right on the entry and on each of
// its attributes, those that its name gives included.
func (s *Session) Add(entry *Entry) error {
	return s.submit(request{Action: addAction, Entry: entry})
}

// submit makes a change with the rights of the user.
func (s *Session) submit(r request) error {
	r.User, r.Refer, r.Extras = s.bindDN, s.refer, s.extras
	if s.transaction != nil {
		s.transaction.updates = append(s.transaction.updates, update{session: s, request: r})
		return nil
	}
	// The other server has its own schema, so this comes before every other check.
	if err := s.locateDN(r.target()); errors.Is(err, ErrReferral) {
		return err
	}
	if err := s.permitGuess(&r); err != nil {
		return err
	}
	reply, err := s.backend.send(context.Background(), r)
	if err != nil {
		return s.failure(&r, err)
	}
	return s.receive(reply)
}

// failure returns the error for the client when the leader did not make a change.
func (s *Session) failure(r *request, err error) error {
	if r.guess && errors.Is(err, ErrNoSuchAttribute) {
		// The answer tells the same as a failed login, so it counts as one.
		s.backend.RecordAuthFailure(r.DN)
		return ErrInvalidCredentials
	}
	if !errors.Is(err, ErrReferral) {
		return err
	}
	// The leader knew the referral first. Its answer does not hold the URIs.
	if err := s.locateDN(r.target()); errors.Is(err, ErrReferral) {
		return err
	}
	return replica.ErrUnavailable
}

func (s *Session) permitAdd(entry *Entry) error {
	if entry == nil || entry.DN == "" {
		return ErrInvalidEntry
	}
	name, err := s.backend.entryName(entry.DN)
	if err != nil {
		return err
	}
	names := slices.Collect(maps.Keys(entry.Attributes))
	for _, value := range name.Name().Values {
		names = append(names, value.Type)
	}
	if err := s.require(acl.Add, name.Key(), names...); err != nil {
		return err
	}
	return s.backend.checkWritable(names...)
}

// Modify changes an entry. The user needs the write right on each changed
// attribute.
func (s *Session) Modify(dn string, changes []Modification) error {
	return s.submit(request{Action: modifyAction, DN: dn, Changes: changes})
}

func (s *Session) permitModify(dn string, changes []Modification) error {
	names := make([]string, len(changes))
	for i, change := range changes {
		names[i] = change.Attribute
	}
	if err := s.requireOn(dn, acl.Write, names...); err != nil {
		return err
	}
	return s.backend.checkWritable(names...)
}

// Delete removes an entry. The user needs the delete right on it.
func (s *Session) Delete(dn string) error {
	return s.submit(request{Action: deleteAction, DN: dn})
}

// ModifyDN renames or moves an entry with everything below it. The user needs
// the delete right on every old DN and the add right on every new DN.
func (s *Session) ModifyDN(req *ModifyDNRequest) error {
	return s.submit(request{Action: moveAction, Move: req})
}

// permitMove checks the rights for one entry of a moved tree.
func (s *Session) permitMove(from, to schema.DN) error {
	if s.own {
		return nil
	}
	if err := s.require(acl.Delete, from.Key()); err != nil {
		return err
	}
	if err := s.require(acl.Add, to.Key()); err != nil {
		return err
	}
	if s.isHiddenPart(from.Key()) {
		return ErrMultipleServers
	}
	for _, value := range to.Name().Values {
		if err := s.backend.checkWritable(value.Type); err != nil {
			return err
		}
	}
	return nil
}

// Compare tells if the attribute or one of its subtypes has the value, by the
// equality rule of the type. An entry without them gives ErrNoSuchAttribute. The
// user needs the compare right on the attribute, and subtypes without this right
// do not count. The value of a password is the plain password, and a compare
// counts as a login attempt, because it can find a password in the same way.
func (s *Session) Compare(dn, attribute, value string) (bool, error) {
	located := s.locateDN(dn)
	if errors.Is(located, ErrReferral) {
		return false, located
	}
	wanted, known := s.backend.attributeTypes().Describe(attribute)
	if !known {
		return false, fmt.Errorf("%w: %s", ErrUndefinedAttribute, attribute)
	}
	target, err := s.backend.entryName(dn)
	if err != nil {
		return false, err
	}
	if err := cmp.Or(s.require(acl.Compare, target.Key(), attribute), located); err != nil {
		return false, err
	}
	stored, err := s.backend.getShown(target.Key())
	if err == nil {
		err = s.assert(stored)
	}
	if err != nil {
		return false, err
	}
	return s.compareEntry(stored, wanted, attribute, value)
}

func (s *Session) compareEntry(stored *storage.Entry, wanted schema.Description, attribute, value string) (bool, error) {
	entry := convertFromStorageEntry(stored)
	for name, value := range computedAttributes(entry.DN) {
		entry.SetAttribute(name, value)
	}
	compared := s.comparable(entry, stored.Key, wanted)
	if len(compared) == 0 {
		return false, fmt.Errorf("%w: %s", ErrNoSuchAttribute, attribute)
	}
	if isPasswordAttribute(attribute) {
		return s.backend.comparePassword(entry, compared, value)
	}
	if err := s.backend.checkAssertion(wanted.Type, attribute, value); err != nil {
		return false, err
	}
	return slices.ContainsFunc(compared, func(name string) bool { return s.backend.hasValue(entry, name, value) }), nil
}

// checkAssertion tells if the equality rule of the type takes the value.
func (b *ObaBackend) checkAssertion(attributeType *schema.AttributeType, attribute, value string) error {
	comparison, found := b.attributeTypes().Equality(attributeType)
	if !found {
		return fmt.Errorf("%w: %s", ErrNoEqualityRule, attribute)
	}
	if _, valid := comparison.Assertion([]byte(value)); !valid {
		return fmt.Errorf("%w: %s", ErrInvalidValue, attribute)
	}
	return nil
}

// hasValue tells if the attribute of the entry has the value of a request.
func (b *ObaBackend) hasValue(entry *Entry, name, value string) bool {
	return slices.ContainsFunc(entry.GetAttribute(name), b.equalTo(name, value))
}

// equalTo returns the function that tells if a stored value of the attribute is
// equal to the value of a request.
func (b *ObaBackend) equalTo(name, value string) func(stored string) bool {
	comparison, found := b.attributeTypes().Equality(b.typeOf(name))
	if !found {
		return func(string) bool { return false }
	}
	wanted, valid := comparison.Assertion([]byte(value))
	return func(stored string) bool {
		prepared, comparable := comparison.Value([]byte(stored))
		return valid && comparable && prepared == wanted
	}
}

// comparable returns the names of the attributes of the entry that the wanted
// one covers and that the user may compare. Nobody can compare an old password.
func (s *Session) comparable(entry *Entry, key schema.Key, wanted schema.Description) []string {
	types := s.backend.attributeTypes()
	return slices.DeleteFunc(entry.AttributeNames(), func(name string) bool {
		description, known := types.Describe(name)
		return !known || isPasswordHistory(name) || !types.Covers(wanted, description) || !entry.HasAttribute(name) ||
			s.require(acl.Compare, key, name) != nil
	})
}

func (b *ObaBackend) comparePassword(entry *Entry, names []string, value string) (bool, error) {
	if b.IsAccountLocked(entry.DN) {
		return false, ErrAccountLocked
	}
	matches := slices.ContainsFunc(names, func(name string) bool {
		return slices.ContainsFunc(entry.GetAttribute(name), func(stored string) bool {
			return server.VerifyPassword(value, stored) == nil
		})
	})
	if !matches {
		b.RecordAuthFailure(entry.DN)
	}
	return matches && b.passwordExpired(entry) == nil, nil
}

// UnlockAccount unlocks an account. The user needs the write right on the
// attribute that holds the lock.
func (s *Session) UnlockAccount(dn string) error {
	return s.backend.unlockAccount(request{Action: unlockAction, DN: dn, User: s.bindDN})
}

// LockStatus tells if an account is locked. The user needs the read right on the
// attribute that holds the lock.
func (s *Session) LockStatus(dn string) (bool, error) {
	if err := s.requireOn(dn, acl.Read, AccountLockedAttribute); err != nil {
		return false, err
	}
	return s.backend.LockStatus(dn)
}

// scan calls visit for each stored entry in the scope and stops at its first
// error. Errors of visit are returned unchanged. The filter only spares reads:
// visit gets every entry that matches and also others. A nil filter gives all.
func (b *ObaBackend) scan(base schema.DN, scope storage.Scope, f *filter.Filter, visit func(*storage.Entry) error) error {
	return b.view(func(txn any) error { return b.scanIn(txn, base, scope, f, visit) })
}

// scanIn is scan in a transaction of the caller.
func (b *ObaBackend) scanIn(txn any, base schema.DN, scope storage.Scope, f *filter.Filter, visit func(*storage.Entry) error) error {
	iter := b.data.SearchByFilter(txn, base.String(), scope, b.indexFilter(f))
	defer iter.Close()

	for iter.Next() {
		if entry := iter.Entry(); entry != nil {
			if err := visit(entry); err != nil {
				return err
			}
		}
	}
	return wrapStorageError(iter.Error())
}

func toStrings(values [][]byte) []string {
	result := make([]string, len(values))
	for i, value := range values {
		result[i] = string(value)
	}
	return result
}
