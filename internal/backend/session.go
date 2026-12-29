package backend

import (
	"context"
	"errors"
	"fmt"
	"maps"
	"slices"
	"strings"
	"time"

	"github.com/KilimcininKorOglu/oba/internal/acl"
	"github.com/KilimcininKorOglu/oba/internal/filter"
	"github.com/KilimcininKorOglu/oba/internal/schema"
	"github.com/KilimcininKorOglu/oba/internal/server"
	"github.com/KilimcininKorOglu/oba/internal/storage"
	"github.com/KilimcininKorOglu/oba/internal/storage/radix"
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
	// AccessTo returns the access of a user to an entry. An empty bind DN is an
	// anonymous user.
	AccessTo(bindDN, targetDN string) acl.Access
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
	bindDN  string
	root    bool
	closed  bool // The account may not work any more, see CheckAccount.
}

// As returns the session of the user who logged in as bindDN. An empty DN is an
// anonymous user. The access rules do not limit the root account of the
// configuration, so a wrong rule cannot lock out the administrator. The user of a
// closed account has no rights. Make a new session for each operation, because
// only As looks at the state of the account.
func (b *ObaBackend) As(bindDN string) *Session {
	return &Session{
		backend: b,
		bindDN:  normalizeDN(bindDN),
		root:    b.isRoot(bindDN),
		closed:  b.CheckAccount(bindDN) != nil,
	}
}

// access returns what the user may do with the entry dn.
func (s *Session) access(dn string) acl.Access {
	if s.root {
		return acl.FullAccess()
	}
	if s.closed {
		return acl.Access{}
	}
	// The schema holds no data of the directory, and a client needs it to work with
	// the entries. checkTarget refuses each change of it.
	if s.bindDN != "" && s.backend.isSubschema(dn) {
		return acl.FullAccess()
	}
	if s.backend.accessPolicy == nil {
		return acl.Access{}
	}
	return s.backend.accessPolicy.AccessTo(s.bindDN, dn)
}

// require returns ErrInsufficientAccess when the user does not have the right on
// the entry and on each of the attributes.
func (s *Session) require(right acl.Right, dn string, attributes ...string) error {
	access := s.access(normalizeDN(dn))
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
}

// Search returns the entries that match the request and that the user may find,
// with the attributes that the user may read. At a limit it returns the entries
// found so far and ErrSizeLimitExceeded or ErrTimeLimitExceeded. The search stops
// with the error of ctx when ctx ends.
func (s *Session) Search(ctx context.Context, req SearchRequest) ([]*Entry, error) {
	base := req.BaseDN
	if base != "" {
		var err error
		if base, err = writtenDN(base); err != nil {
			return nil, err
		}
	}
	var deadline time.Time
	if req.TimeLimit > 0 {
		deadline = time.Now().Add(req.TimeLimit)
	}

	evaluator := filter.NewEvaluator(s.backend.attributeTypes())
	var results []*Entry
	err := s.backend.scanShown(base, req.Scope, req.Filter, func(stored *storage.Entry) error {
		if err := ctx.Err(); err != nil {
			return err
		}
		if !deadline.IsZero() && time.Now().After(deadline) {
			return ErrTimeLimitExceeded
		}
		entry := s.show(stored, req.Filter, evaluator)
		if entry == nil {
			return nil
		}
		if req.SizeLimit > 0 && len(results) == req.SizeLimit {
			return ErrSizeLimitExceeded
		}
		results = append(results, entry)
		return nil
	})
	return results, err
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
	return s.show(stored, f, filter.NewEvaluator(s.backend.attributeTypes()))
}

func (s *Session) show(stored *storage.Entry, f *filter.Filter, evaluator *filter.Evaluator) *Entry {
	access := s.access(normalizeDN(stored.DN))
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
		if !isPasswordAttribute(name) {
			add(name, values...)
		}
	}
	// RFC 4512, 4.2: every entry names its schema.
	add(attrSubschemaSubentry, []byte(SubschemaDN))
	if f != nil && !evaluator.Evaluate(f, searchable) {
		return nil
	}
	return shown
}

// CanFind tells if the user may find an entry with this DN.
func (s *Session) CanFind(dn string) bool {
	return s.access(normalizeDN(dn)).Allows(acl.Search)
}

// Exists tells if there is an entry dn that the user may find.
func (s *Session) Exists(dn string) (bool, error) {
	name, err := writtenDN(dn)
	if err != nil {
		return false, err
	}
	if !s.CanFind(name) {
		return false, nil
	}
	_, err = s.backend.getShown(name)
	if errors.Is(err, ErrEntryNotFound) {
		return false, nil
	}
	return err == nil, err
}

// MatchedDN returns the nearest entry above dn that the user may find, in the
// spelling of dn, or "" when there is none. RFC 4511, 4.1.9: a client gets it
// with the result noSuchObject.
func (s *Session) MatchedDN(dn string) (string, error) {
	parts := radix.SplitDN(dn)
	for i := 1; i < len(parts); i++ {
		above := strings.Join(parts[i:], ",")
		if exists, err := s.Exists(above); err != nil || exists {
			return above, err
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
	r.User = s.bindDN
	return s.backend.submit(context.Background(), r)
}

func (s *Session) permitAdd(entry *Entry) error {
	if entry == nil || entry.DN == "" {
		return ErrInvalidEntry
	}
	naming, err := s.backend.namingValues(entry.DN)
	if err != nil {
		return err
	}
	names := slices.Collect(maps.Keys(entry.Attributes))
	for _, value := range naming {
		names = append(names, value.Type)
	}
	if err := s.require(acl.Add, entry.DN, names...); err != nil {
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
	if dn == "" {
		return ErrInvalidDN
	}
	names := make([]string, len(changes))
	for i, change := range changes {
		names[i] = change.Attribute
	}
	if err := s.require(acl.Write, dn, names...); err != nil {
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
func (s *Session) permitMove(oldDN, newDN string) error {
	if err := s.require(acl.Delete, oldDN); err != nil {
		return err
	}
	if err := s.require(acl.Add, newDN); err != nil {
		return err
	}
	naming, err := s.backend.namingValues(newDN)
	if err != nil {
		return err
	}
	for _, value := range naming {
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
	wanted, known := s.backend.attributeTypes().Describe(attribute)
	if !known {
		return false, fmt.Errorf("%w: %s", ErrUndefinedAttribute, attribute)
	}
	if err := s.require(acl.Compare, dn, attribute); err != nil {
		return false, err
	}
	stored, err := s.backend.getShown(normalizeDN(dn))
	if err != nil {
		return false, err
	}
	entry := convertFromStorageEntry(stored)
	entry.SetAttribute(attrSubschemaSubentry, SubschemaDN)
	compared := s.comparable(entry, wanted)
	if len(compared) == 0 {
		return false, fmt.Errorf("%w: %s", ErrNoSuchAttribute, attribute)
	}
	if isPasswordAttribute(attribute) {
		return s.backend.comparePassword(entry, compared, value)
	}
	comparison, found := s.backend.attributeTypes().Equality(wanted.Type)
	if !found {
		return false, fmt.Errorf("%w: %s", ErrNoEqualityRule, attribute)
	}
	if _, valid := comparison.Assertion([]byte(value)); !valid {
		return false, fmt.Errorf("%w: %s", ErrInvalidValue, attribute)
	}
	return slices.ContainsFunc(compared, func(name string) bool { return s.backend.hasValue(entry, name, value) }), nil
}

// hasValue tells if the attribute of the entry has the value of a request.
func (b *ObaBackend) hasValue(entry *Entry, name, value string) bool {
	comparison, found := b.attributeTypes().Equality(b.typeOf(name))
	if !found {
		return false
	}
	wanted, valid := comparison.Assertion([]byte(value))
	return valid && slices.ContainsFunc(entry.GetAttribute(name), func(stored string) bool {
		prepared, valid := comparison.Value([]byte(stored))
		return valid && prepared == wanted
	})
}

// comparable returns the names of the attributes of the entry that the wanted
// one covers and that the user may compare.
func (s *Session) comparable(entry *Entry, wanted schema.Description) []string {
	types := s.backend.attributeTypes()
	return slices.DeleteFunc(entry.AttributeNames(), func(name string) bool {
		description, known := types.Describe(name)
		return !known || !types.Covers(wanted, description) || !entry.HasAttribute(name) ||
			s.require(acl.Compare, entry.DN, name) != nil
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
	return matches, nil
}

// UnlockAccount unlocks an account. The user needs the write right on the
// attribute that holds the lock.
func (s *Session) UnlockAccount(dn string) error {
	return s.backend.unlockAccount(request{Action: unlockAction, DN: dn, User: s.bindDN})
}

// LockStatus tells if an account is locked. The user needs the read right on the
// attribute that holds the lock.
func (s *Session) LockStatus(dn string) (bool, error) {
	if err := s.require(acl.Read, dn, AccountLockedAttribute); err != nil {
		return false, err
	}
	return s.backend.LockStatus(dn)
}

// scan calls visit for each stored entry in the scope and stops at its first
// error. Errors of visit are returned unchanged. The filter only spares reads:
// visit gets every entry that matches and also others. A nil filter gives all.
func (b *ObaBackend) scan(baseDN string, scope storage.Scope, f *filter.Filter, visit func(*storage.Entry) error) error {
	return b.view(func(txn any) error {
		iter := b.data.SearchByFilter(txn, baseDN, scope, b.indexFilter(f))
		defer iter.Close()

		for iter.Next() {
			if entry := iter.Entry(); entry != nil {
				if err := visit(entry); err != nil {
					return err
				}
			}
		}
		return wrapStorageError(iter.Error())
	})
}

func toStrings(values [][]byte) []string {
	result := make([]string, len(values))
	for i, value := range values {
		result[i] = string(value)
	}
	return result
}
