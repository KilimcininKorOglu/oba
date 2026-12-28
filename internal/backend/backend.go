// Package backend provides the LDAP backend interface that wraps the storage engine
// and provides LDAP-specific operations including authentication, entry validation,
// and coordination with the storage layer.
package backend

import (
	"crypto/rand"
	"errors"
	"fmt"
	"strings"
	"sync"
	"time"

	"github.com/KilimcininKorOglu/oba/internal/acl"
	"github.com/KilimcininKorOglu/oba/internal/config"
	"github.com/KilimcininKorOglu/oba/internal/filter"
	"github.com/KilimcininKorOglu/oba/internal/password"
	"github.com/KilimcininKorOglu/oba/internal/schema"
	"github.com/KilimcininKorOglu/oba/internal/server"
	"github.com/KilimcininKorOglu/oba/internal/storage"
	"github.com/KilimcininKorOglu/oba/internal/storage/stream"
)

// Backend errors.
var (
	// ErrInvalidCredentials is returned when authentication fails.
	ErrInvalidCredentials = errors.New("backend: invalid credentials")
	// ErrEntryNotFound is returned when an entry is not found.
	ErrEntryNotFound = errors.New("backend: entry not found")
	// ErrEntryExists is returned when an entry already exists.
	ErrEntryExists = errors.New("backend: entry already exists")
	// ErrInvalidDN is returned when a DN is invalid.
	ErrInvalidDN = errors.New("backend: invalid DN")
	// ErrInvalidEntry is returned when an entry is invalid.
	ErrInvalidEntry = errors.New("backend: invalid entry")
	// ErrStorageError is returned when a storage operation fails.
	ErrStorageError = errors.New("backend: storage error")
	// ErrNotAllowedOnNonLeaf is returned when trying to delete an entry with children.
	ErrNotAllowedOnNonLeaf = errors.New("backend: operation not allowed on non-leaf entry")
	// ErrAccountDisabled is returned when trying to bind with a disabled account.
	ErrAccountDisabled = errors.New("backend: account is disabled")
	// ErrAccountLocked is returned when trying to bind with a locked account.
	ErrAccountLocked = errors.New("backend: account is locked")
	// ErrInvalidPlacement is returned when an entry is not under the correct organizational unit.
	ErrInvalidPlacement = errors.New("backend: invalid entry placement")
)

// PasswordAttribute is the standard LDAP attribute name for user passwords.
const PasswordAttribute = "userpassword"

// AccountDisabledAttribute is the attribute name for account disabled status.
const AccountDisabledAttribute = "obadisabled"

// AccountLockedAttribute holds the time at which an administrator locked the
// account, for example with "oba user lock".
const AccountLockedAttribute = "pwdaccountlockedtime"

// Backend defines the interface for LDAP backend operations.
// It wraps the storage engine and provides LDAP-specific functionality.
type Backend interface {
	// Bind authenticates a user with the given DN and password.
	// Returns nil if authentication succeeds, or an error otherwise.
	Bind(dn, password string) error

	// Search searches for entries matching the given criteria.
	// baseDN is the base distinguished name for the search.
	// scope is the search scope (base, one-level, or subtree).
	// f is the search filter.
	// Returns matching entries or an error.
	Search(baseDN string, scope int, f *filter.Filter) ([]*Entry, error)

	// Add adds a new entry to the directory.
	// Returns an error if the entry already exists or is invalid.
	Add(entry *Entry) error

	// AddWithBindDN adds a new entry to the directory with operational attributes.
	// The bindDN is used to set creatorsName and modifiersName.
	// Returns an error if the entry already exists or is invalid.
	AddWithBindDN(entry *Entry, bindDN string) error

	// Delete removes an entry from the directory.
	// Returns an error if the entry does not exist.
	Delete(dn string) error

	// HasChildren returns true if the entry has child entries.
	HasChildren(dn string) (bool, error)

	// Modify modifies an existing entry.
	// Returns an error if the entry does not exist or the modifications are invalid.
	Modify(dn string, changes []Modification) error

	// ModifyWithBindDN modifies an existing entry with operational attributes.
	// The bindDN is used to set modifiersName.
	// Returns an error if the entry does not exist or the modifications are invalid.
	ModifyWithBindDN(dn string, changes []Modification, bindDN string) error

	// IsAccountLocked checks if an account is locked due to too many failed attempts.
	IsAccountLocked(dn string) bool

	// RecordAuthFailure records a failed authentication attempt.
	RecordAuthFailure(dn string)

	// RecordAuthSuccess records a successful authentication and clears failure history.
	RecordAuthSuccess(dn string)
}

// ObaBackend implements the Backend interface using the ObaDB storage engine.
type ObaBackend struct {
	engine       storage.StorageEngine
	schema       *schema.Schema
	rootDN       string
	rootPW       string
	changeStream *stream.Broker

	// Cluster mode support
	clusterWriter ClusterWriter

	locks *entryLocks

	// Security settings (hot-reloadable)
	rateLimitEnabled  bool
	rateLimitAttempts int
	rateLimitDuration time.Duration
	passwordPolicy    *password.Policy
	accountLockouts   map[string]*password.AccountLockout
	securityMu        sync.RWMutex
}

// ClusterWriter interface for cluster-aware write operations.
// When set, write operations are routed through this interface for Raft consensus.
type ClusterWriter interface {
	Put(entry *storage.Entry) error
	Delete(dn string) error
	ModifyDN(oldDN string, newEntry *storage.Entry) error
	IsLeader() bool
}

// NewBackend creates a new ObaBackend with the given storage engine and configuration.
func NewBackend(engine storage.StorageEngine, cfg *config.Config) *ObaBackend {
	b := &ObaBackend{
		engine:          engine,
		changeStream:    stream.NewBroker(),
		locks:           newEntryLocks(),
		accountLockouts: make(map[string]*password.AccountLockout),
	}

	if cfg != nil {
		b.rootDN = normalizeDN(cfg.Directory.RootDN)
		b.rootPW = cfg.Directory.RootPassword

		// Initialize security settings
		b.rateLimitEnabled = cfg.Security.RateLimit.Enabled
		b.rateLimitAttempts = cfg.Security.RateLimit.MaxAttempts
		b.rateLimitDuration = cfg.Security.RateLimit.LockoutDuration

		if cfg.Security.PasswordPolicy.Enabled {
			b.passwordPolicy = &password.Policy{
				Enabled:          cfg.Security.PasswordPolicy.Enabled,
				MinLength:        cfg.Security.PasswordPolicy.MinLength,
				RequireUppercase: cfg.Security.PasswordPolicy.RequireUppercase,
				RequireLowercase: cfg.Security.PasswordPolicy.RequireLowercase,
				RequireDigit:     cfg.Security.PasswordPolicy.RequireDigit,
				RequireSpecial:   cfg.Security.PasswordPolicy.RequireSpecial,
				MaxAge:           cfg.Security.PasswordPolicy.MaxAge,
				HistoryCount:     cfg.Security.PasswordPolicy.HistoryCount,
			}
		}
	}

	return b
}

// CreateBaseEntries creates the entry baseDN with ou=users and ou=groups below
// it, if baseDN does not exist. In cluster mode the entries go through Raft like
// every other write, so only the leader can call it.
func (b *ObaBackend) CreateBaseEntries(baseDN string) error {
	if baseDN == "" {
		return nil
	}
	base := normalizeDN(baseDN)
	if _, err := b.getEntry(base); !errors.Is(err, ErrEntryNotFound) {
		return err
	}

	// The base entry comes last: it marks the set as complete, so an interrupted
	// run is finished by the next one.
	for _, entry := range []*Entry{
		organizationalUnit("users", base),
		organizationalUnit("groups", base),
		baseEntry(base),
	} {
		if err := b.Add(entry); err != nil && !errors.Is(err, ErrEntryExists) {
			return fmt.Errorf("create base entry %s: %w", entry.DN, err)
		}
	}
	return nil
}

func organizationalUnit(name, base string) *Entry {
	entry := NewEntry("ou=" + name + "," + base)
	entry.SetAttribute("objectClass", "organizationalUnit", "top")
	entry.SetAttribute("ou", name)
	return entry
}

func baseEntry(base string) *Entry {
	entry := NewEntry(base)
	entry.SetAttribute("objectClass", "organization", "dcObject", "top")
	if dc := extractDCFromDN(base); dc != "" {
		entry.SetAttribute("dc", dc)
		entry.SetAttribute("o", dc)
	}
	return entry
}

// extractDCFromDN extracts the first dc component from a DN.
// e.g., "dc=example,dc=com" -> "example"
func extractDCFromDN(dn string) string {
	parts := strings.SplitSeq(strings.ToLower(dn), ",")
	for part := range parts {
		part = strings.TrimSpace(part)
		if strings.HasPrefix(part, "dc=") {
			return part[3:]
		}
	}
	return ""
}

// SetSchema sets the schema for entry validation.
func (b *ObaBackend) SetSchema(s *schema.Schema) {
	b.schema = s
}

// SetClusterWriter sets the cluster writer for cluster-aware write operations.
// When set, all write operations (Add, Delete, Modify, ModifyDN) are routed
// through the cluster writer for Raft consensus replication.
func (b *ObaBackend) SetClusterWriter(cw ClusterWriter) {
	b.clusterWriter = cw
}

// Bind authenticates a user with the given DN and password.
// It first checks for root DN (admin) bind, then looks up the entry
// in storage and verifies the password hash.
func (b *ObaBackend) Bind(dn, password string) error {
	if dn == "" {
		// Anonymous bind - always succeeds
		return nil
	}

	normalizedDN := normalizeDN(dn)

	// Check for root DN (admin) bind
	if b.isRoot(normalizedDN) {
		return b.verifyRootPassword(password)
	}

	entry, err := b.getEntry(normalizedDN)
	if errors.Is(err, ErrEntryNotFound) {
		entry = NewEntry(normalizedDN) // It has no password, so the login fails below.
	} else if err != nil {
		return err
	}

	// The state of the account comes after the password, because only its owner
	// may learn that the account exists.
	if err := verifyEntryPassword(entry, password); err != nil {
		return err
	}
	if b.isAccountDisabled(entry) {
		return ErrAccountDisabled
	}
	if entry.HasAttribute(AccountLockedAttribute) {
		return ErrAccountLocked
	}
	return nil
}

// isRoot tells if dn is the root account of the configuration.
func (b *ObaBackend) isRoot(dn string) bool {
	return b.rootDN != "" && normalizeDN(dn) == b.rootDN
}

// verifyRootPassword verifies the password against the root password.
func (b *ObaBackend) verifyRootPassword(password string) error {
	if b.rootPW == "" {
		return ErrInvalidCredentials
	}

	err := server.VerifyPassword(password, b.rootPW)
	if err != nil {
		return ErrInvalidCredentials
	}

	return nil
}

// unknownPasswordHash returns the hash that takes the place of a missing one.
var unknownPasswordHash = sync.OnceValues(func() (string, error) {
	return server.HashPassword(rand.Text(), server.SchemePBKDF2SHA512)
})

// verifyEntryPassword verifies the password against the entry's userPassword
// attribute. Without a stored password the check takes as long as with one.
func verifyEntryPassword(entry *Entry, password string) error {
	passwords := entry.GetAttribute(PasswordAttribute)
	if len(passwords) == 0 {
		hash, err := unknownPasswordHash()
		if err != nil {
			return err
		}
		passwords = []string{hash}
	}

	// Try each stored password (there may be multiple)
	for _, storedPassword := range passwords {
		err := server.VerifyPassword(password, storedPassword)
		if err == nil {
			return nil
		}
	}

	return ErrInvalidCredentials
}

// isAccountDisabled checks if an account has the disabled attribute set to true.
func (b *ObaBackend) isAccountDisabled(entry *Entry) bool {
	disabled := entry.GetAttribute(AccountDisabledAttribute)
	if len(disabled) == 0 {
		return false
	}
	val := strings.ToLower(disabled[0])
	return val == "true" || val == "1" || val == "yes"
}

// Search returns the entries in the scope that match the filter. Without a filter
// it returns all entries in the scope.
func (b *ObaBackend) Search(baseDN string, scope int, f *filter.Filter) ([]*Entry, error) {
	normalizedBaseDN := normalizeDN(baseDN)
	matcher := &filterMatcherWrapper{filter: f, evaluator: filter.NewEvaluator(b.schema)}

	var results []*Entry
	err := b.view(func(txn any) error {
		// The engine search by filter covers only the whole subtree.
		var iter storage.Iterator
		if f != nil && storage.Scope(scope) == storage.ScopeSubtree {
			iter = b.engine.SearchByFilter(txn, normalizedBaseDN, matcher)
		} else {
			iter = b.engine.SearchByDN(txn, normalizedBaseDN, storage.Scope(scope))
		}
		defer iter.Close()

		for iter.Next() {
			if storageEntry := iter.Entry(); storageEntry != nil && matcher.Match(storageEntry) {
				results = append(results, convertFromStorageEntry(storageEntry))
			}
		}
		return wrapStorageError(iter.Error())
	})
	if err != nil {
		return nil, err
	}
	return results, nil
}

// Add adds a new entry to the directory.
// This is a convenience method that calls AddWithBindDN with an empty bindDN.
func (b *ObaBackend) Add(entry *Entry) error {
	return b.AddWithBindDN(entry, "")
}

// AddWithBindDN adds a new entry to the directory with operational attributes.
// The bindDN is used to set creatorsName and modifiersName.
func (b *ObaBackend) AddWithBindDN(entry *Entry, bindDN string) error {
	if entry == nil || entry.DN == "" {
		return ErrInvalidEntry
	}

	normalizedDN := normalizeDN(entry.DN)
	entry.DN = normalizedDN

	// Set operational attributes for add operation
	SetOperationalAttrs(entry, OpAdd, bindDN)

	if err := b.protectEntry(entry, bindDN); err != nil {
		return err
	}
	if err := b.checkEntry(entry); err != nil {
		return err
	}

	defer b.locks.lock(normalizedDN)()
	storageEntry := convertToStorageEntry(entry)
	if err := b.insert(storageEntry); err != nil {
		return err
	}

	// Emit change event after successful commit
	b.emitChange(stream.OpInsert, normalizedDN, storageEntry)

	return nil
}

// insert stores a new entry. It returns ErrEntryExists when the DN is taken.
func (b *ObaBackend) insert(entry *storage.Entry) error {
	if b.clusterWriter == nil {
		return b.update(func(txn any) error {
			if err := b.checkAbsent(txn, entry.DN); err != nil {
				return err
			}
			return wrapStorageError(b.engine.Put(txn, entry))
		})
	}

	// The checks read local data; the write itself goes through Raft.
	err := b.view(func(txn any) error {
		// Reject orphan writes under managed OUs early.
		if dnUnderOU(entry.DN, "users") || dnUnderOU(entry.DN, "groups") {
			if err := b.checkParent(txn, entry.DN); err != nil {
				return err
			}
		}
		return b.checkAbsent(txn, entry.DN)
	})
	if err != nil {
		return err
	}
	return b.put(entry)
}

// Delete removes an entry from the directory.
func (b *ObaBackend) Delete(dn string) error {
	if dn == "" {
		return ErrInvalidDN
	}

	normalizedDN := normalizeDN(dn)
	defer b.locks.lock(normalizedDN)()

	var err error
	if b.clusterWriter != nil {
		// The check reads local data; the delete itself goes through Raft.
		err = b.view(func(txn any) error { return b.checkDeletable(txn, normalizedDN) })
		if err == nil {
			err = wrapStorageError(b.clusterWriter.Delete(normalizedDN))
		}
	} else {
		err = b.deleteLocal(normalizedDN)
	}
	if err != nil {
		return err
	}

	// Emit change event after successful commit
	b.emitChange(stream.OpDelete, normalizedDN, nil)

	return nil
}

// HasChildren returns true if the entry has child entries.
func (b *ObaBackend) HasChildren(dn string) (bool, error) {
	if dn == "" {
		return false, ErrInvalidDN
	}

	normalizedDN := normalizeDN(dn)

	var hasChildren bool
	err := b.view(func(txn any) error {
		var err error
		hasChildren, err = b.engine.HasChildren(txn, normalizedDN)
		return err
	})
	return hasChildren, err
}

// Modify modifies an existing entry.
// This is a convenience method that calls ModifyWithBindDN with an empty bindDN.
func (b *ObaBackend) Modify(dn string, changes []Modification) error {
	return b.ModifyWithBindDN(dn, changes, "")
}

// ModifyWithBindDN modifies an existing entry with operational attributes.
// The bindDN is used to set modifiersName.
func (b *ObaBackend) ModifyWithBindDN(dn string, changes []Modification, bindDN string) error {
	if dn == "" {
		return ErrInvalidDN
	}

	if len(changes) == 0 {
		return nil
	}

	normalizedDN := normalizeDN(dn)

	changes, err := b.protectChanges(changes, bindDN)
	if err != nil {
		return err
	}

	defer b.locks.lock(normalizedDN)()
	entry, err := b.getEntry(normalizedDN)
	if err != nil {
		return err
	}
	for _, mod := range changes {
		applyModification(entry, mod)
	}

	// Set operational attributes for modify operation
	SetOperationalAttrs(entry, OpModify, bindDN)

	if err := b.checkEntry(entry); err != nil {
		return err
	}

	modifiedStorageEntry := convertToStorageEntry(entry)
	if err := b.put(modifiedStorageEntry); err != nil {
		return err
	}

	// Emit change event after successful commit
	b.emitChange(stream.OpUpdate, normalizedDN, modifiedStorageEntry)

	return nil
}

// getEntry retrieves an entry by DN.
func (b *ObaBackend) getEntry(dn string) (*Entry, error) {
	var entry *Entry
	err := b.view(func(txn any) error {
		storageEntry, err := b.engine.Get(txn, dn)
		if err != nil {
			return ErrEntryNotFound
		}
		entry = convertFromStorageEntry(storageEntry)
		return nil
	})
	if err != nil {
		return nil, err
	}
	return entry, nil
}

// validateEntry validates an entry against the schema.
func (b *ObaBackend) validateEntry(entry *Entry) error {
	if b.schema == nil {
		return nil
	}

	// Convert to schema entry for validation
	schemaEntry := &schema.Entry{
		DN:         entry.DN,
		Attributes: make(map[string][][]byte),
	}

	for name, values := range entry.Attributes {
		byteValues := make([][]byte, len(values))
		for i, v := range values {
			byteValues[i] = []byte(v)
		}
		schemaEntry.Attributes[name] = byteValues
	}

	validator := schema.NewValidator(b.schema)
	return validator.ValidateEntry(schemaEntry)
}

// convertToStorageEntry converts a backend Entry to a storage Entry.
func convertToStorageEntry(entry *Entry) *storage.Entry {
	storageEntry := storage.NewEntry(entry.DN)

	for name, values := range entry.Attributes {
		byteValues := make([][]byte, len(values))
		for i, v := range values {
			byteValues[i] = []byte(v)
		}
		storageEntry.SetAttribute(name, byteValues)
	}

	return storageEntry
}

// convertFromStorageEntry converts a storage Entry to a backend Entry.
func convertFromStorageEntry(storageEntry *storage.Entry) *Entry {
	entry := NewEntry(storageEntry.DN)

	for name, values := range storageEntry.Attributes {
		stringValues := make([]string, len(values))
		for i, v := range values {
			stringValues[i] = string(v)
		}
		// Use lowercase attribute name for internal storage
		entry.Attributes[strings.ToLower(name)] = stringValues
	}

	return entry
}

// filterMatcherWrapper wraps a filter.Filter to implement storage.FilterMatcher.
type filterMatcherWrapper struct {
	filter    *filter.Filter
	evaluator *filter.Evaluator
}

// Match implements storage.FilterMatcher.
func (w *filterMatcherWrapper) Match(entry *storage.Entry) bool {
	if w.filter == nil || entry == nil {
		return true
	}

	// Convert storage entry to filter entry
	filterEntry := filter.NewEntry(entry.DN)
	for name, values := range entry.Attributes {
		filterEntry.SetAttribute(name, values...)
	}

	return w.evaluator.Evaluate(w.filter, filterEntry)
}

// normalizeDN returns the one spelling of a DN that names an entry in the
// storage, the access rules, the lockouts and the root account: lowercase and
// without spaces around the parts.
func normalizeDN(dn string) string {
	return acl.NewMatcher().NormalizeDN(dn)
}

// wrapStorageError wraps a storage error with a backend error.
func wrapStorageError(err error) error {
	if err == nil {
		return nil
	}
	return fmt.Errorf("backend: %w", err)
}

// Watch creates a new change stream subscription with the given filter.
// Returns a Subscriber that receives matching events on its Channel.
func (b *ObaBackend) Watch(filter stream.WatchFilter) *stream.Subscriber {
	return b.changeStream.Subscribe(filter)
}

// WatchWithResume creates a subscription and replays events from the given token.
// Returns stream.ErrTokenTooOld if the token is older than the oldest event in the replay buffer.
func (b *ObaBackend) WatchWithResume(filter stream.WatchFilter, resumeToken uint64) (*stream.Subscriber, error) {
	return b.changeStream.SubscribeWithResume(filter, resumeToken)
}

// Unwatch removes a subscription by ID.
func (b *ObaBackend) Unwatch(id stream.SubscriberID) {
	b.changeStream.Unsubscribe(id)
}

// ChangeStreamStats returns statistics about the change stream broker.
func (b *ObaBackend) ChangeStreamStats() stream.BrokerStats {
	return b.changeStream.Stats()
}

// emitChange publishes a change event to all matching subscribers.
func (b *ObaBackend) emitChange(op stream.OperationType, dn string, entry *storage.Entry) {
	if !b.changeStream.HasSubscribers() {
		return
	}
	b.changeStream.Publish(stream.ChangeEvent{
		Operation: op,
		DN:        dn,
		Entry:     entry,
	})
}

// Close closes the backend and releases resources.
func (b *ObaBackend) Close() {
	if b.changeStream != nil {
		b.changeStream.Close()
	}
}

// SearchByDN searches for entries by DN with the given scope.
// Returns an iterator over matching entries.
func (b *ObaBackend) SearchByDN(baseDN string, scope storage.Scope) storage.Iterator {
	txn, err := b.engine.Begin()
	if err != nil {
		return &errorIterator{err: wrapStorageError(err)}
	}
	return storage.NewTxIterator(b.engine, txn, b.engine.SearchByDN(txn, baseDN, scope))
}

// errorIterator returns an error on first access.
type errorIterator struct {
	err error
}

func (it *errorIterator) Next() bool            { return false }
func (it *errorIterator) Entry() *storage.Entry { return nil }
func (it *errorIterator) Error() error          { return it.err }
func (it *errorIterator) Close()                {}

// Ensure ObaBackend implements Backend interface.
var _ Backend = (*ObaBackend)(nil)

// SetRateLimitConfig updates rate limit settings at runtime.
func (b *ObaBackend) SetRateLimitConfig(enabled bool, maxAttempts int, lockoutDuration time.Duration) {
	b.securityMu.Lock()
	defer b.securityMu.Unlock()

	b.rateLimitEnabled = enabled
	b.rateLimitAttempts = maxAttempts
	b.rateLimitDuration = lockoutDuration

	// Update existing lockouts with new settings
	for _, lockout := range b.accountLockouts {
		lockout.SetMaxFailures(maxAttempts)
		lockout.SetLockoutDuration(lockoutDuration)
	}
}

// GetRateLimitConfig returns the current rate limit configuration.
func (b *ObaBackend) GetRateLimitConfig() (enabled bool, maxAttempts int, lockoutDuration time.Duration) {
	b.securityMu.RLock()
	defer b.securityMu.RUnlock()
	return b.rateLimitEnabled, b.rateLimitAttempts, b.rateLimitDuration
}

// SetPasswordPolicy updates password policy settings at runtime.
func (b *ObaBackend) SetPasswordPolicy(policy *password.Policy) {
	b.securityMu.Lock()
	defer b.securityMu.Unlock()
	b.passwordPolicy = policy
}

// GetPasswordPolicy returns the current password policy.
func (b *ObaBackend) GetPasswordPolicy() *password.Policy {
	b.securityMu.RLock()
	defer b.securityMu.RUnlock()
	return b.passwordPolicy
}

// GetAccountLockout returns the lockout state for a DN.
func (b *ObaBackend) GetAccountLockout(dn string) *password.AccountLockout {
	b.securityMu.Lock()
	defer b.securityMu.Unlock()

	normalizedDN := normalizeDN(dn)
	lockout, exists := b.accountLockouts[normalizedDN]
	if !exists {
		lockout = password.NewAccountLockout(b.rateLimitAttempts, b.rateLimitDuration, 0)
		b.accountLockouts[normalizedDN] = lockout
	}
	return lockout
}

// IsAccountLocked checks if failed logins have locked an account. Bind checks the
// lock of an administrator, because only a client with the password may learn it.
func (b *ObaBackend) IsAccountLocked(dn string) bool {
	enabled, _, _ := b.GetRateLimitConfig()
	return enabled && b.GetAccountLockout(dn).IsLocked()
}

// LockStatus tells if an account is locked, by failed logins or by an
// administrator.
func (b *ObaBackend) LockStatus(dn string) (bool, error) {
	if b.IsAccountLocked(dn) {
		return true, nil
	}
	entry, err := b.getEntry(normalizeDN(dn))
	if errors.Is(err, ErrEntryNotFound) {
		return false, nil
	}
	return err == nil && entry.HasAttribute(AccountLockedAttribute), err
}

// RecordAuthFailure records a failed authentication attempt.
func (b *ObaBackend) RecordAuthFailure(dn string) {
	if enabled, _, _ := b.GetRateLimitConfig(); enabled {
		b.GetAccountLockout(dn).RecordFailure()
	}
}

// RecordAuthSuccess records a successful authentication.
func (b *ObaBackend) RecordAuthSuccess(dn string) {
	if enabled, _, _ := b.GetRateLimitConfig(); enabled {
		b.GetAccountLockout(dn).RecordSuccess()
	}
}

// UnlockAccount removes both locks of an account, the one of failed logins and
// the one of an administrator. An account without an entry, such as the root
// account, has only the first one.
func (b *ObaBackend) UnlockAccount(dn, bindDN string) error {
	b.GetAccountLockout(dn).Unlock()

	entry, err := b.getEntry(normalizeDN(dn))
	if errors.Is(err, ErrEntryNotFound) {
		return nil
	}
	if err != nil || !entry.HasAttribute(AccountLockedAttribute) {
		return err
	}
	return b.ModifyWithBindDN(dn, []Modification{{Type: ModDelete, Attribute: AccountLockedAttribute}}, bindDN)
}

// Stats returns storage engine statistics.
func (b *ObaBackend) Stats() *storage.EngineStats {
	return b.engine.Stats()
}

// GetLockedAccountCount returns the number of currently locked accounts.
func (b *ObaBackend) GetLockedAccountCount() int {
	b.securityMu.RLock()
	defer b.securityMu.RUnlock()

	count := 0
	for _, lockout := range b.accountLockouts {
		if lockout.IsLocked() {
			count++
		}
	}
	return count
}

// GetDisabledAccountCount returns the number of disabled accounts.
func (b *ObaBackend) GetDisabledAccountCount() int {
	entries, err := b.Search("", 2, nil) // subtree search from root
	if err != nil {
		return 0
	}

	count := 0
	for _, entry := range entries {
		if values := entry.GetAttribute(AccountDisabledAttribute); len(values) > 0 {
			if strings.EqualFold(values[0], "true") {
				count++
			}
		}
	}
	return count
}
