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

	"github.com/KilimcininKorOglu/oba/internal/config"
	"github.com/KilimcininKorOglu/oba/internal/filter"
	"github.com/KilimcininKorOglu/oba/internal/password"
	"github.com/KilimcininKorOglu/oba/internal/schema"
	"github.com/KilimcininKorOglu/oba/internal/server"
	"github.com/KilimcininKorOglu/oba/internal/storage"
	"github.com/KilimcininKorOglu/oba/internal/storage/engine"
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

// Backend is what a protocol handler needs to serve clients. It holds no
// operation without an access check: a handler reaches the entries only through
// the session of its user.
type Backend interface {
	// Bind authenticates a user with the given DN and password.
	// Returns nil if authentication succeeds, or an error otherwise.
	Bind(dn, password string) error

	// As returns the session of the user who logged in as bindDN.
	As(bindDN string) *Session

	// CheckAccount returns an error when a logged-in user may not work any more.
	CheckAccount(dn string) error

	// IsAccountLocked checks if an account is locked due to too many failed attempts.
	IsAccountLocked(dn string) bool

	// RecordAuthFailure records a failed authentication attempt.
	RecordAuthFailure(dn string)

	// RecordAuthSuccess records a successful authentication and clears failure history.
	RecordAuthSuccess(dn string)
}

// ObaBackend implements the Backend interface on a replicated database.
type ObaBackend struct {
	store        Store
	data         storage.Reader
	schema       *schema.Schema
	rootDN       string
	rootPW       string
	changeStream *ChangeFeed
	accessPolicy AccessPolicy
	recent       recentLogins
	loginWriter  sync.WaitGroup

	// Security settings (hot-reloadable)
	rateLimitEnabled  bool
	rateLimitAttempts int
	rateLimitDuration time.Duration
	passwordPolicy    *password.Policy
	securityMu        sync.RWMutex
}

// NewBackend creates a new ObaBackend. The feed must be the listener of the
// store.
func NewBackend(store Store, feed *ChangeFeed, cfg *config.Config) *ObaBackend {
	b := &ObaBackend{
		store:        store,
		data:         store.Data(),
		changeStream: feed,
		recent:       newRecentLogins(),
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

	store.Handle(entryChanges, b.service())
	return b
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
	return b.accountClosed(entry)
}

// CheckAccount returns an error when the user who logged in as dn may not work
// any more, because an administrator disabled, locked, renamed or deleted the
// account. The lock of failed logins does not count, or else everybody could end
// the work of a user with wrong passwords.
func (b *ObaBackend) CheckAccount(dn string) error {
	if dn == "" || b.isRoot(dn) {
		return nil
	}
	entry, err := b.getEntry(normalizeDN(dn))
	if err != nil {
		return err
	}
	return b.accountClosed(entry)
}

// accountClosed returns an error when an administrator closed the account.
func (b *ObaBackend) accountClosed(entry *Entry) error {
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
			iter = b.data.SearchByFilter(txn, normalizedBaseDN, matcher)
		} else {
			iter = b.data.SearchByDN(txn, normalizedBaseDN, storage.Scope(scope))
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

// HasChildren returns true if the entry has child entries.
func (b *ObaBackend) HasChildren(dn string) (bool, error) {
	if dn == "" {
		return false, ErrInvalidDN
	}

	normalizedDN := normalizeDN(dn)

	var hasChildren bool
	err := b.view(func(txn any) error {
		var err error
		hasChildren, err = b.data.HasChildren(txn, normalizedDN)
		return err
	})
	return hasChildren, err
}

// getEntry retrieves an entry by DN.
func (b *ObaBackend) getEntry(dn string) (*Entry, error) {
	stored, err := b.getStored(dn)
	if err != nil {
		return nil, err
	}
	return convertFromStorageEntry(stored), nil
}

// getStored returns the stored entry, or ErrEntryNotFound.
func (b *ObaBackend) getStored(dn string) (*storage.Entry, error) {
	var entry *storage.Entry
	err := b.view(func(txn any) error {
		var err error
		entry, err = b.data.Get(txn, dn)
		if errors.Is(err, engine.ErrEntryNotFound) {
			return ErrEntryNotFound
		}
		return wrapStorageError(err)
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
// without spaces around the parts. An invalid DN names no entry and stays as it
// is.
func normalizeDN(dn string) string {
	canonical, err := writtenDN(dn)
	if err != nil {
		return dn
	}
	return canonical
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
	filter.BaseDN = normalizeDN(filter.BaseDN)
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

// Close ends the background work and the subscriptions. Call it before the store
// closes.
func (b *ObaBackend) Close() {
	b.loginWriter.Wait()
	b.changeStream.Close()
}

// Ensure ObaBackend implements Backend interface.
var _ Backend = (*ObaBackend)(nil)

// SetRateLimitConfig updates rate limit settings at runtime.
func (b *ObaBackend) SetRateLimitConfig(enabled bool, maxAttempts int, lockoutDuration time.Duration) {
	b.securityMu.Lock()
	defer b.securityMu.Unlock()

	b.rateLimitEnabled = enabled
	b.rateLimitAttempts = maxAttempts
	b.rateLimitDuration = lockoutDuration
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

// Stats returns storage engine statistics.
func (b *ObaBackend) Stats() *storage.EngineStats {
	return b.data.Stats()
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
