// Package backend provides the LDAP backend interface that wraps the storage engine
// and provides LDAP-specific operations including authentication, entry validation,
// and coordination with the storage layer.
package backend

import (
	"cmp"
	"crypto/rand"
	"errors"
	"fmt"
	"strings"
	"sync"
	"time"

	"github.com/KilimcininKorOglu/oba/internal/config"
	"github.com/KilimcininKorOglu/oba/internal/filter"
	"github.com/KilimcininKorOglu/oba/internal/ldap"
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

// Backend is what a protocol handler needs to serve clients. It holds no
// operation without an access check: a handler reaches the entries only through
// the session of its user.
type Backend interface {
	// Bind authenticates a user with the given DN and password.
	// Returns nil if authentication succeeds, or an error otherwise.
	Bind(dn, password string) error

	// As returns the session of the user who logged in as bindDN.
	As(bindDN string) *Session

	// Select returns the selection for the attribute list of a search.
	Select(requested ...string) *Selection

	// OrderBy returns the order for the sort keys of a search.
	OrderBy(keys []ldap.SortKey) (*Order, *SortError)

	// Matches tells if a filter matches an entry that is not in the directory.
	Matches(entry *Entry, f *filter.Filter) bool

	// CheckAccount returns an error when a logged-in user may not work any more.
	CheckAccount(dn string) error

	// Account returns the DN of the open account with this name, for a login that
	// needs no password.
	Account(dn string) (string, error)

	// ParseDN reads a DN.
	ParseDN(dn string) (schema.DN, error)

	// IsAccountLocked checks if an account is locked due to too many failed attempts.
	IsAccountLocked(dn string) bool

	// RecordAuthFailure records a failed authentication attempt.
	RecordAuthFailure(dn string)

	// RecordAuthSuccess records a successful authentication and clears failure history.
	RecordAuthSuccess(dn string)

	// ChangePasswordOf changes the password of a user who is not logged in.
	ChangePasswordOf(dn, oldPassword string, newPassword *string) (generated string, err error)
}

// ObaBackend implements the Backend interface on a replicated database.
type ObaBackend struct {
	*shared

	// Only the changes of a Transaction have these. The backend reads through txn,
	// which shows the changes before, and takes new hashes from hashes and the
	// results of comparisons from tests.
	txn    any
	hashes map[string][]string
	tests  passwordTests
}

// shared is the state of a backend.
type shared struct {
	store        Store
	data         storage.Reader
	rootDN       string
	rootPW       string
	changeStream *ChangeFeed
	accessPolicy AccessPolicy
	recent       recentLogins
	loginWriter  sync.WaitGroup
	now          func() time.Time // For the age of the passwords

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
	b := &ObaBackend{shared: &shared{
		store:        store,
		data:         store.Data(),
		changeStream: feed,
		recent:       newRecentLogins(),
		now:          time.Now,
	}}

	if cfg != nil {
		b.rootDN = cfg.Directory.RootDN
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

// baseEntry returns the first entry of the directory. Its class depends on the
// attribute that names it, which the entry gets later from its name.
func (b *ObaBackend) baseEntry(base string) (*Entry, error) {
	name, err := b.entryName(base)
	if err != nil {
		return nil, err
	}
	names := name.Name().Values
	entry := NewEntry(base)
	switch names[0].Type {
	case "ou":
		entry.SetAttribute(attrObjectClass, "organizationalUnit")
	case "c":
		entry.SetAttribute(attrObjectClass, "country")
	case "l", "st", "street":
		entry.SetAttribute(attrObjectClass, "locality")
	case "o":
		entry.SetAttribute(attrObjectClass, "organization")
	case "dc":
		entry.SetAttribute(attrObjectClass, "organization", "dcObject")
		entry.SetAttribute("o", names[0].Value)
	default:
		entry.SetAttribute(attrObjectClass, "organization", "extensibleObject")
		entry.SetAttribute("o", names[0].Value)
	}
	return entry, nil
}

// Bind authenticates a user with the given DN and password.
// It first checks for root DN (admin) bind, then looks up the entry
// in storage and verifies the password hash.
func (b *ObaBackend) Bind(dn, password string) error {
	if dn == "" {
		// Anonymous bind - always succeeds
		return nil
	}

	// Check for root DN (admin) bind
	if b.isRoot(dn) {
		return b.verifyRootPassword(password)
	}

	entry, err := b.accountEntry(dn)
	if errors.Is(err, ErrEntryNotFound) || errors.Is(err, ErrInvalidDN) {
		entry = NewEntry(dn) // It has no password, so the login fails below.
	} else if err != nil {
		return err
	}

	// The state of the account comes after the password, because only its owner
	// may learn that the account exists.
	if err := verifyEntryPassword(entry, password); err != nil {
		return err
	}
	return cmp.Or(b.accountClosed(entry), b.passwordExpired(entry))
}

// accountEntry returns the entry of a user. An entry that another server holds is
// no account of this one, so it counts as missing.
func (b *ObaBackend) accountEntry(dn string) (*Entry, error) {
	name, err := b.entryName(dn)
	if err != nil {
		return nil, err
	}
	elsewhere, err := b.isElsewhere(name.Key())
	if err != nil {
		return nil, err
	}
	if elsewhere {
		return nil, ErrEntryNotFound
	}
	return b.getEntry(dn)
}

// CheckAccount returns an error when the user who logged in as dn may not work
// any more, because an administrator disabled, locked, renamed or deleted the
// account. The lock of failed logins does not count, or else everybody could end
// the work of a user with wrong passwords.
func (b *ObaBackend) CheckAccount(dn string) error {
	if dn == "" || b.isRoot(dn) {
		return nil
	}
	_, err := b.Account(dn)
	return err
}

// Account returns the DN of an account as it is stored. The entry must exist and
// be open. The root account of the configuration has only its password.
func (b *ObaBackend) Account(dn string) (string, error) {
	if b.isRoot(dn) {
		return "", ErrInvalidCredentials
	}
	entry, err := b.accountEntry(dn)
	if err != nil {
		return "", err
	}
	if err := b.accountClosed(entry); err != nil {
		return "", err
	}
	return entry.DN, nil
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
	evaluator := filter.NewEvaluator(b.attributeTypes())

	var results []*Entry
	base, err := b.ParseDN(baseDN)
	if err != nil {
		return nil, err
	}
	err = b.scan(base, storage.Scope(scope), f, func(stored *storage.Entry) error {
		if f == nil || evaluator.Evaluate(f, &filter.Entry{DN: stored.DN, Attributes: stored.Attributes}) {
			results = append(results, convertFromStorageEntry(stored))
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	return results, nil
}

// HasChildren returns true if the entry has child entries.
func (b *ObaBackend) HasChildren(dn string) (bool, error) {
	name, err := b.entryName(dn)
	if err != nil {
		return false, err
	}
	var hasChildren bool
	err = b.view(func(txn any) error {
		var err error
		hasChildren, err = b.data.HasChildren(txn, name.String())
		return err
	})
	return hasChildren, err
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

// wrapStorageError wraps a storage error with a backend error.
func wrapStorageError(err error) error {
	if err == nil {
		return nil
	}
	return fmt.Errorf("backend: %w", err)
}

// Watch subscribes to the changes of the entries in the scope of baseDN. The
// channel of the subscriber gets the changes with one of the operations.
func (b *ObaBackend) Watch(baseDN string, scope storage.Scope, operations ...stream.OperationType) (*stream.Subscriber, error) {
	base, err := b.ParseDN(baseDN)
	if err != nil {
		return nil, err
	}
	return b.changeStream.Subscribe(stream.WatchFilter{Base: base.Key(), Scope: int(scope), Operations: operations}), nil
}

// WatchWithResume creates a subscription and replays events from the given token.
// Returns stream.ErrTokenTooOld if the token is older than the oldest event in the replay buffer.
func (b *ObaBackend) WatchWithResume(filter stream.WatchFilter, resumeToken uint64) (*stream.Subscriber, error) {
	return b.changeStream.SubscribeWithResume(filter, resumeToken)
}

// Changed returns a channel that closes at the next change of an entry, of the access
// rules or of the schema.
func (b *ObaBackend) Changed() <-chan struct{} { return b.changeStream.Next() }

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
