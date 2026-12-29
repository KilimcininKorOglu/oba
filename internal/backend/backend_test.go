// Package backend provides the LDAP backend interface tests.
package backend

import (
	"errors"
	"testing"

	"github.com/KilimcininKorOglu/oba/internal/config"
	"github.com/KilimcininKorOglu/oba/internal/filter"
	"github.com/KilimcininKorOglu/oba/internal/server"
	"github.com/KilimcininKorOglu/oba/internal/storage"
	"github.com/KilimcininKorOglu/oba/internal/testutil"
)

// TestNewBackend tests creating a new backend.
func TestNewBackend(t *testing.T) {
	engine := newTestStore(t)
	cfg := &config.Config{
		Directory: config.DirectoryConfig{
			RootDN:       "cn=admin,dc=example,dc=com",
			RootPassword: "{CLEARTEXT}secret",
		},
	}

	backend := engine.backend(cfg)

	if backend == nil {
		t.Fatal("expected backend to be created")
	}

	if backend.rootDN != "cn=admin,dc=example,dc=com" {
		t.Errorf("expected rootDN to be 'cn=admin,dc=example,dc=com', got '%s'", backend.rootDN)
	}
}

// TestNewBackendNilConfig tests creating a backend with nil config.
func TestNewBackendNilConfig(t *testing.T) {
	engine := newTestStore(t)
	backend := engine.backend(nil)

	if backend == nil {
		t.Fatal("expected backend to be created")
	}

	if backend.rootDN != "" {
		t.Errorf("expected rootDN to be empty, got '%s'", backend.rootDN)
	}
}

// TestBindAnonymous tests anonymous bind.
func TestBindAnonymous(t *testing.T) {
	engine := newTestStore(t)
	backend := engine.backend(nil)

	err := backend.Bind("", "")
	if err != nil {
		t.Errorf("expected anonymous bind to succeed, got error: %v", err)
	}
}

// TestBindRootDN tests root DN bind.
func TestBindRootDN(t *testing.T) {
	engine := newTestStore(t)
	cfg := &config.Config{
		Directory: config.DirectoryConfig{
			RootDN:       "cn=admin,dc=example,dc=com",
			RootPassword: "{CLEARTEXT}secret",
		},
	}
	backend := engine.backend(cfg)

	tests := []struct {
		name     string
		dn       string
		password string
		wantErr  bool
	}{
		{"correct password", "cn=admin,dc=example,dc=com", "secret", false},
		{"wrong password", "cn=admin,dc=example,dc=com", "wrong", true},
		{"case insensitive DN", "CN=Admin,DC=Example,DC=Com", "secret", false},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			err := backend.Bind(tt.dn, tt.password)
			if (err != nil) != tt.wantErr {
				t.Errorf("Bind() error = %v, wantErr %v", err, tt.wantErr)
			}
		})
	}
}

// TestBindUserEntry tests binding with a user entry.
func TestBindUserEntry(t *testing.T) {
	engine := newTestStore(t)
	backend := engine.backend(nil)

	// Create a user entry with a password
	hashedPassword, _ := server.HashPassword("userpassword", server.SchemeSHA256)
	userEntry := storage.NewEntry("uid=alice,ou=users,dc=example,dc=com")
	userEntry.SetStringAttribute("objectclass", "person", "inetOrgPerson")
	userEntry.SetStringAttribute("uid", "alice")
	userEntry.SetStringAttribute("cn", "Alice Smith")
	userEntry.SetStringAttribute("userpassword", hashedPassword)
	engine.put(userEntry)

	tests := []struct {
		name     string
		dn       string
		password string
		wantErr  bool
	}{
		{"correct password", "uid=alice,ou=users,dc=example,dc=com", "userpassword", false},
		{"wrong password", "uid=alice,ou=users,dc=example,dc=com", "wrongpassword", true},
		{"non-existent user", "uid=bob,ou=users,dc=example,dc=com", "password", true},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			err := backend.Bind(tt.dn, tt.password)
			if (err != nil) != tt.wantErr {
				t.Errorf("Bind() error = %v, wantErr %v", err, tt.wantErr)
			}
		})
	}
}

// TestBindNoPassword tests binding with an entry that has no password.
func TestBindNoPassword(t *testing.T) {
	engine := newTestStore(t)
	backend := engine.backend(nil)

	// Create a user entry without a password
	userEntry := storage.NewEntry("uid=alice,ou=users,dc=example,dc=com")
	userEntry.SetStringAttribute("objectclass", "person")
	userEntry.SetStringAttribute("uid", "alice")
	engine.put(userEntry)

	err := backend.Bind("uid=alice,ou=users,dc=example,dc=com", "anypassword")
	if !errors.Is(err, ErrInvalidCredentials) {
		t.Errorf("expected ErrInvalidCredentials, got %v", err)
	}
}

// storedUser returns the stored form of a person.
func storedUser(dn, uid string) *storage.Entry {
	entry := storage.NewEntry(dn)
	entry.SetStringAttribute("objectclass", "inetOrgPerson")
	entry.SetStringAttribute("uid", uid)
	entry.SetStringAttribute("cn", uid)
	entry.SetStringAttribute("sn", uid)
	return entry
}

// TestAdd tests adding entries.
func TestAdd(t *testing.T) {
	engine := newTestStore(t)
	backend := engine.backend(nil)

	entry := newUser("uid=alice,ou=users,dc=example,dc=com", "alice")

	err := backend.Add(entry)
	if err != nil {
		t.Fatalf("Add() error = %v", err)
	}

	// Verify entry was added
	if _, ok := engine.get("uid=alice,ou=users,dc=example,dc=com"); !ok {
		t.Error("expected entry to be added to storage")
	}
}

// TestAddDuplicate tests adding a duplicate entry.
func TestAddDuplicate(t *testing.T) {
	engine := newTestStore(t)
	backend := engine.backend(nil)

	// Add first entry
	entry := newUser("uid=alice,ou=users,dc=example,dc=com", "alice")

	err := backend.Add(entry)
	if err != nil {
		t.Fatalf("first Add() error = %v", err)
	}

	// Try to add duplicate
	err = backend.Add(entry)
	if err != ErrEntryExists {
		t.Errorf("expected ErrEntryExists, got %v", err)
	}
}

// TestAddInvalidEntry tests adding invalid entries.
func TestAddInvalidEntry(t *testing.T) {
	engine := newTestStore(t)
	backend := engine.backend(nil)

	tests := []struct {
		name    string
		entry   *Entry
		wantErr error
	}{
		{"nil entry", nil, ErrInvalidEntry},
		{"empty DN", NewEntry(""), ErrInvalidEntry},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			err := backend.Add(tt.entry)
			if err != tt.wantErr {
				t.Errorf("Add() error = %v, wantErr %v", err, tt.wantErr)
			}
		})
	}
}

func TestAddRejectsUserOutsideUsersOU(t *testing.T) {
	engine := newTestStore(t)
	backend := engine.backend(nil)

	entry := NewEntry("uid=alice,ou=groups,dc=example,dc=com")
	entry.SetAttribute("objectclass", "inetOrgPerson", "person")
	entry.SetAttribute("uid", "alice")
	entry.SetAttribute("cn", "Alice")

	err := backend.Add(entry)
	if !errors.Is(err, ErrInvalidPlacement) {
		t.Fatalf("expected ErrInvalidPlacement, got %v", err)
	}
}

func TestAddWithBindDNRejectsUserOutsideUsersOUWithMixedCaseObjectClassKey(t *testing.T) {
	engine := newTestStore(t)
	backend := engine.backend(nil)

	entry := &Entry{
		DN: "uid=wrong,ou=groups,dc=example,dc=com",
		Attributes: map[string][]string{
			"objectClass": {"inetOrgPerson", "person"},
			"uid":         {"wrong"},
			"cn":          {"Wrong"},
			"sn":          {"Wrong"},
		},
	}

	err := backend.AddWithBindDN(entry, "cn=admin,dc=example,dc=com")
	if !errors.Is(err, ErrInvalidPlacement) {
		t.Fatalf("expected ErrInvalidPlacement, got %v", err)
	}
}

// TestDelete tests deleting entries.
func TestDelete(t *testing.T) {
	engine := newTestStore(t)
	backend := engine.backend(nil)

	// Add an entry first
	entry := storage.NewEntry("uid=alice,ou=users,dc=example,dc=com")
	entry.SetStringAttribute("objectclass", "person")
	engine.put(entry)

	err := backend.Delete("uid=alice,ou=users,dc=example,dc=com")
	if err != nil {
		t.Fatalf("Delete() error = %v", err)
	}

	// Verify entry was deleted
	if _, ok := engine.get("uid=alice,ou=users,dc=example,dc=com"); ok {
		t.Error("expected entry to be deleted from storage")
	}
}

// TestDeleteNonExistent tests deleting a non-existent entry.
func TestDeleteNonExistent(t *testing.T) {
	engine := newTestStore(t)
	backend := engine.backend(nil)

	err := backend.Delete("uid=nonexistent,dc=example,dc=com")
	if err != ErrEntryNotFound {
		t.Errorf("expected ErrEntryNotFound, got %v", err)
	}
}

// TestDeleteInvalidDN tests deleting with invalid DN.
func TestDeleteInvalidDN(t *testing.T) {
	engine := newTestStore(t)
	backend := engine.backend(nil)

	err := backend.Delete("")
	if !errors.Is(err, ErrInvalidDN) {
		t.Errorf("expected ErrInvalidDN, got %v", err)
	}
}

// TestHasChildren tests checking if an entry has children.
func TestHasChildren(t *testing.T) {
	engine := newTestStore(t)
	backend := engine.backend(nil)

	// Add parent entry
	parent := storage.NewEntry("ou=users,dc=example,dc=com")
	parent.SetStringAttribute("objectclass", "organizationalUnit")
	engine.put(parent)

	// Add child entry
	child := storage.NewEntry("uid=alice,ou=users,dc=example,dc=com")
	child.SetStringAttribute("objectclass", "person")
	engine.put(child)

	// Parent should have children
	hasChildren, err := backend.HasChildren("ou=users,dc=example,dc=com")
	if err != nil {
		t.Fatalf("HasChildren() error = %v", err)
	}
	if !hasChildren {
		t.Error("expected parent to have children")
	}

	// Child should not have children
	hasChildren, err = backend.HasChildren("uid=alice,ou=users,dc=example,dc=com")
	if err != nil {
		t.Fatalf("HasChildren() error = %v", err)
	}
	if hasChildren {
		t.Error("expected child to not have children")
	}
}

// TestHasChildrenInvalidDN tests HasChildren with invalid DN.
func TestHasChildrenInvalidDN(t *testing.T) {
	engine := newTestStore(t)
	backend := engine.backend(nil)

	_, err := backend.HasChildren("")
	if !errors.Is(err, ErrInvalidDN) {
		t.Errorf("expected ErrInvalidDN, got %v", err)
	}
}

// TestDeleteWithChildren tests that Delete fails for non-leaf entries.
func TestDeleteWithChildren(t *testing.T) {
	engine := newTestStore(t)
	backend := engine.backend(nil)

	// Add parent entry
	parent := storage.NewEntry("ou=users,dc=example,dc=com")
	parent.SetStringAttribute("objectclass", "organizationalUnit")
	engine.put(parent)

	// Add child entry
	child := storage.NewEntry("uid=alice,ou=users,dc=example,dc=com")
	child.SetStringAttribute("objectclass", "person")
	engine.put(child)

	// Try to delete parent - should fail
	err := backend.Delete("ou=users,dc=example,dc=com")
	if err != ErrNotAllowedOnNonLeaf {
		t.Errorf("expected ErrNotAllowedOnNonLeaf, got %v", err)
	}

	// Verify parent was not deleted
	if _, ok := engine.get("ou=users,dc=example,dc=com"); !ok {
		t.Error("expected parent entry to still exist")
	}
}

// TestModify tests modifying entries.
func TestModify(t *testing.T) {
	engine := newTestStore(t)
	backend := engine.backend(nil)

	// Add an entry first
	entry := storedUser("uid=alice,ou=users,dc=example,dc=com", "alice")
	entry.SetStringAttribute("mail", "alice@example.com")
	engine.put(entry)

	// Modify the entry
	changes := []Modification{
		{Type: ModReplace, Attribute: "cn", Values: []string{"Alice Smith"}},
		{Type: ModAdd, Attribute: "telephonenumber", Values: []string{"555-1234"}},
		{Type: ModDelete, Attribute: "mail", Values: nil},
	}

	err := backend.Modify("uid=alice,ou=users,dc=example,dc=com", changes)
	if err != nil {
		t.Fatalf("Modify() error = %v", err)
	}

	// Verify modifications
	modified, ok := engine.get("uid=alice,ou=users,dc=example,dc=com")
	if !ok {
		t.Fatal("expected entry to exist")
	}

	// Check cn was replaced
	cn := modified.GetAttribute("cn")
	if len(cn) != 1 || string(cn[0]) != "Alice Smith" {
		t.Errorf("expected cn to be 'Alice Smith', got %v", cn)
	}

	// Check telephonenumber was added
	phone := modified.GetAttribute("telephonenumber")
	if len(phone) != 1 || string(phone[0]) != "555-1234" {
		t.Errorf("expected telephonenumber to be '555-1234', got %v", phone)
	}

	// Check mail was deleted
	mail := modified.GetAttribute("mail")
	if len(mail) != 0 {
		t.Errorf("expected mail to be deleted, got %v", mail)
	}
}

// TestModifyNonExistent tests modifying a non-existent entry.
func TestModifyNonExistent(t *testing.T) {
	engine := newTestStore(t)
	backend := engine.backend(nil)

	changes := []Modification{
		{Type: ModReplace, Attribute: "cn", Values: []string{"Test"}},
	}

	err := backend.Modify("uid=nonexistent,dc=example,dc=com", changes)
	if err != ErrEntryNotFound {
		t.Errorf("expected ErrEntryNotFound, got %v", err)
	}
}

// RFC 4511, 4.6: the entry of the request must exist, also when the list of
// changes is empty.
func TestModifyEmptyChanges(t *testing.T) {
	b := newDirectory(t)
	checkUnchanged(t, b, func() {
		testutil.NoError(t, b.Modify(testAliceDN, nil))
		testutil.NoError(t, b.Modify(testAliceDN, []Modification{}))
		if err := b.Modify(testCarolDN, nil); !errors.Is(err, ErrEntryNotFound) {
			t.Errorf("modify of a missing entry = %v, want %v", err, ErrEntryNotFound)
		}
	})
}

// TestModifyInvalidDN tests modifying with invalid DN.
func TestModifyInvalidDN(t *testing.T) {
	engine := newTestStore(t)
	backend := engine.backend(nil)

	changes := []Modification{
		{Type: ModReplace, Attribute: "cn", Values: []string{"Test"}},
	}

	err := backend.Modify("", changes)
	if !errors.Is(err, ErrInvalidDN) {
		t.Errorf("expected ErrInvalidDN, got %v", err)
	}
}

// TestSearch tests searching entries.
func TestSearch(t *testing.T) {
	engine := newTestStore(t)
	backend := engine.backend(nil)

	// Add some entries
	entry1 := storage.NewEntry("uid=alice,ou=users,dc=example,dc=com")
	entry1.SetStringAttribute("objectclass", "person")
	entry1.SetStringAttribute("uid", "alice")
	entry1.SetStringAttribute("cn", "Alice Smith")
	engine.put(entry1)

	entry2 := storage.NewEntry("uid=bob,ou=users,dc=example,dc=com")
	entry2.SetStringAttribute("objectclass", "person")
	entry2.SetStringAttribute("uid", "bob")
	entry2.SetStringAttribute("cn", "Bob Jones")
	engine.put(entry2)

	// Search without filter
	results, err := backend.Search("ou=users,dc=example,dc=com", int(storage.ScopeOneLevel), nil)
	if err != nil {
		t.Fatalf("Search() error = %v", err)
	}

	if len(results) != 2 {
		t.Errorf("expected 2 results, got %d", len(results))
	}
}

// TestSearchWithFilter tests searching with a filter.
func TestSearchWithFilter(t *testing.T) {
	engine := newTestStore(t)
	backend := engine.backend(nil)

	// Add some entries
	entry1 := storage.NewEntry("uid=alice,ou=users,dc=example,dc=com")
	entry1.SetStringAttribute("objectclass", "person")
	entry1.SetStringAttribute("uid", "alice")
	entry1.SetStringAttribute("cn", "Alice Smith")
	engine.put(entry1)

	entry2 := storage.NewEntry("uid=bob,ou=users,dc=example,dc=com")
	entry2.SetStringAttribute("objectclass", "person")
	entry2.SetStringAttribute("uid", "bob")
	entry2.SetStringAttribute("cn", "Bob Jones")
	engine.put(entry2)

	// Search with equality filter
	f := filter.NewEqualityFilter("uid", []byte("alice"))
	results, err := backend.Search("dc=example,dc=com", int(storage.ScopeSubtree), f)
	if err != nil {
		t.Fatalf("Search() error = %v", err)
	}

	if len(results) != 1 {
		t.Errorf("expected 1 result, got %d", len(results))
	}

	if len(results) > 0 && results[0].GetFirstAttribute("uid") != "alice" {
		t.Errorf("expected uid to be 'alice', got '%s'", results[0].GetFirstAttribute("uid"))
	}
}

// TestSearchBaseScope tests searching with base scope.
func TestSearchBaseScope(t *testing.T) {
	engine := newTestStore(t)
	backend := engine.backend(nil)

	// Add an entry
	entry := storage.NewEntry("uid=alice,ou=users,dc=example,dc=com")
	entry.SetStringAttribute("objectclass", "person")
	entry.SetStringAttribute("uid", "alice")
	engine.put(entry)

	// Search with base scope
	results, err := backend.Search("uid=alice,ou=users,dc=example,dc=com", int(storage.ScopeBase), nil)
	if err != nil {
		t.Fatalf("Search() error = %v", err)
	}

	if len(results) != 1 {
		t.Errorf("expected 1 result, got %d", len(results))
	}
}

// Entry tests

// TestNewEntry tests creating a new entry.
func TestNewEntry(t *testing.T) {
	entry := NewEntry("uid=alice,dc=example,dc=com")

	if entry == nil {
		t.Fatal("expected entry to be created")
	}

	if entry.DN != "uid=alice,dc=example,dc=com" {
		t.Errorf("expected DN to be 'uid=alice,dc=example,dc=com', got '%s'", entry.DN)
	}

	if entry.Attributes == nil {
		t.Error("expected Attributes to be initialized")
	}
}

// TestEntrySetAttribute tests setting attributes.
func TestEntrySetAttribute(t *testing.T) {
	entry := NewEntry("uid=alice,dc=example,dc=com")

	entry.SetAttribute("cn", "Alice Smith")
	entry.SetAttribute("mail", "alice@example.com", "alice.smith@example.com")

	cn := entry.GetAttribute("cn")
	if len(cn) != 1 || cn[0] != "Alice Smith" {
		t.Errorf("expected cn to be ['Alice Smith'], got %v", cn)
	}

	mail := entry.GetAttribute("mail")
	if len(mail) != 2 {
		t.Errorf("expected mail to have 2 values, got %d", len(mail))
	}
}

// TestEntryGetAttribute tests getting attributes.
func TestEntryGetAttribute(t *testing.T) {
	entry := NewEntry("uid=alice,dc=example,dc=com")
	entry.SetAttribute("cn", "Alice Smith")

	// Test case-insensitive lookup
	cn := entry.GetAttribute("CN")
	if len(cn) != 1 || cn[0] != "Alice Smith" {
		t.Errorf("expected cn to be ['Alice Smith'], got %v", cn)
	}

	// Test non-existent attribute
	nonExistent := entry.GetAttribute("nonexistent")
	if nonExistent != nil {
		t.Errorf("expected nil for non-existent attribute, got %v", nonExistent)
	}
}

// TestEntryGetFirstAttribute tests getting the first attribute value.
func TestEntryGetFirstAttribute(t *testing.T) {
	entry := NewEntry("uid=alice,dc=example,dc=com")
	entry.SetAttribute("cn", "Alice Smith", "Alice")

	first := entry.GetFirstAttribute("cn")
	if first != "Alice Smith" {
		t.Errorf("expected first value to be 'Alice Smith', got '%s'", first)
	}

	// Test non-existent attribute
	nonExistent := entry.GetFirstAttribute("nonexistent")
	if nonExistent != "" {
		t.Errorf("expected empty string for non-existent attribute, got '%s'", nonExistent)
	}
}

// TestEntryHasAttribute tests checking for attribute existence.
func TestEntryHasAttribute(t *testing.T) {
	entry := NewEntry("uid=alice,dc=example,dc=com")
	entry.SetAttribute("cn", "Alice Smith")

	if !entry.HasAttribute("cn") {
		t.Error("expected HasAttribute('cn') to return true")
	}

	if !entry.HasAttribute("CN") {
		t.Error("expected HasAttribute('CN') to return true (case-insensitive)")
	}

	if entry.HasAttribute("nonexistent") {
		t.Error("expected HasAttribute('nonexistent') to return false")
	}
}

// TestEntryAddAttributeValue tests adding attribute values.
func TestEntryAddAttributeValue(t *testing.T) {
	entry := NewEntry("uid=alice,dc=example,dc=com")

	entry.AddAttributeValue("mail", "alice@example.com")
	entry.AddAttributeValue("mail", "alice.smith@example.com")

	mail := entry.GetAttribute("mail")
	if len(mail) != 2 {
		t.Errorf("expected mail to have 2 values, got %d", len(mail))
	}
}

// TestEntryDeleteAttribute tests deleting attributes.
func TestEntryDeleteAttribute(t *testing.T) {
	entry := NewEntry("uid=alice,dc=example,dc=com")
	entry.SetAttribute("cn", "Alice Smith")
	entry.SetAttribute("mail", "alice@example.com")

	entry.DeleteAttribute("mail")

	if entry.HasAttribute("mail") {
		t.Error("expected mail attribute to be deleted")
	}

	if !entry.HasAttribute("cn") {
		t.Error("expected cn attribute to still exist")
	}
}

// TestEntryDeleteAttributeValue tests deleting specific attribute values.
func TestEntryDeleteAttributeValue(t *testing.T) {
	entry := NewEntry("uid=alice,dc=example,dc=com")
	entry.SetAttribute("mail", "alice@example.com", "alice.smith@example.com")

	entry.DeleteAttributeValue("mail", "alice@example.com")

	mail := entry.GetAttribute("mail")
	if len(mail) != 1 || mail[0] != "alice.smith@example.com" {
		t.Errorf("expected mail to be ['alice.smith@example.com'], got %v", mail)
	}

	// Delete last value - attribute should be removed
	entry.DeleteAttributeValue("mail", "alice.smith@example.com")
	if entry.HasAttribute("mail") {
		t.Error("expected mail attribute to be deleted when last value is removed")
	}
}

// TestEntryClone tests cloning an entry.
func TestEntryClone(t *testing.T) {
	entry := NewEntry("uid=alice,dc=example,dc=com")
	entry.SetAttribute("cn", "Alice Smith")
	entry.SetAttribute("mail", "alice@example.com")

	clone := entry.Clone()

	if clone == nil {
		t.Fatal("expected clone to be created")
	}

	if clone.DN != entry.DN {
		t.Errorf("expected clone DN to be '%s', got '%s'", entry.DN, clone.DN)
	}

	// Modify clone and verify original is unchanged
	clone.SetAttribute("cn", "Modified")
	if entry.GetFirstAttribute("cn") != "Alice Smith" {
		t.Error("expected original entry to be unchanged after modifying clone")
	}
}

// TestEntryCloneNil tests cloning a nil entry.
func TestEntryCloneNil(t *testing.T) {
	var entry *Entry
	clone := entry.Clone()

	if clone != nil {
		t.Error("expected clone of nil entry to be nil")
	}
}

// TestEntryAttributeNames tests getting attribute names.
func TestEntryAttributeNames(t *testing.T) {
	entry := NewEntry("uid=alice,dc=example,dc=com")
	entry.SetAttribute("cn", "Alice Smith")
	entry.SetAttribute("mail", "alice@example.com")
	entry.SetAttribute("uid", "alice")

	names := entry.AttributeNames()
	if len(names) != 3 {
		t.Errorf("expected 3 attribute names, got %d", len(names))
	}
}

// TestModificationType tests modification type string representation.
func TestModificationType(t *testing.T) {
	tests := []struct {
		modType  ModificationType
		expected string
	}{
		{ModAdd, "add"},
		{ModDelete, "delete"},
		{ModReplace, "replace"},
		{ModificationType(99), "unknown"},
	}

	for _, tt := range tests {
		t.Run(tt.expected, func(t *testing.T) {
			if tt.modType.String() != tt.expected {
				t.Errorf("expected '%s', got '%s'", tt.expected, tt.modType.String())
			}
		})
	}
}

// TestNewModification tests creating a new modification.
func TestNewModification(t *testing.T) {
	mod := NewModification(ModAdd, "mail", "alice@example.com", "alice.smith@example.com")

	if mod == nil {
		t.Fatal("expected modification to be created")
	}

	if mod.Type != ModAdd {
		t.Errorf("expected type to be ModAdd, got %v", mod.Type)
	}

	if mod.Attribute != "mail" {
		t.Errorf("expected attribute to be 'mail', got '%s'", mod.Attribute)
	}

	if len(mod.Values) != 2 {
		t.Errorf("expected 2 values, got %d", len(mod.Values))
	}
}

// TestMultiValuedAttributes tests that entries support multi-valued attributes.
func TestMultiValuedAttributes(t *testing.T) {
	entry := NewEntry("uid=alice,dc=example,dc=com")

	// Set multiple values
	entry.SetAttribute("objectclass", "top", "person", "inetOrgPerson")
	entry.SetAttribute("mail", "alice@example.com", "alice.smith@example.com", "a.smith@example.com")

	objectClass := entry.GetAttribute("objectclass")
	if len(objectClass) != 3 {
		t.Errorf("expected objectClass to have 3 values, got %d", len(objectClass))
	}

	mail := entry.GetAttribute("mail")
	if len(mail) != 3 {
		t.Errorf("expected mail to have 3 values, got %d", len(mail))
	}

	// Verify all values are present
	expectedOC := []string{"top", "person", "inetOrgPerson"}
	for i, expected := range expectedOC {
		if objectClass[i] != expected {
			t.Errorf("expected objectClass[%d] to be '%s', got '%s'", i, expected, objectClass[i])
		}
	}
}

// ============================================================================
// ModifyDN Tests
// ============================================================================

// TestModifyDN_BasicRename tests basic RDN change.
func TestModifyDN_BasicRename(t *testing.T) {
	engine := newTestStore(t)
	backend := engine.backend(nil)

	// Add an entry
	entry := storedUser("uid=alice,ou=users,dc=example,dc=com", "alice")
	entry.SetStringAttribute("cn", "Alice")
	engine.put(entry)

	// Add parent entry
	parent := storage.NewEntry("ou=users,dc=example,dc=com")
	parent.SetStringAttribute("ou", "users")
	engine.put(parent)

	req := &ModifyDNRequest{
		DN:           "uid=alice,ou=users,dc=example,dc=com",
		NewRDN:       "uid=alice2",
		DeleteOldRDN: true,
	}

	err := backend.ModifyDN(req)
	if err != nil {
		t.Fatalf("ModifyDN failed: %v", err)
	}

	// Verify old entry is gone
	if _, ok := engine.get("uid=alice,ou=users,dc=example,dc=com"); ok {
		t.Error("old entry should be deleted")
	}

	// Verify new entry exists
	newEntry, ok := engine.get("uid=alice2,ou=users,dc=example,dc=com")
	if !ok {
		t.Fatal("new entry should exist")
	}

	// Verify DN is updated
	if newEntry.DN != "uid=alice2,ou=users,dc=example,dc=com" {
		t.Errorf("DN = %q, want %q", newEntry.DN, "uid=alice2,ou=users,dc=example,dc=com")
	}
}

// TestModifyDN_MoveToNewParent tests moving an entry to a new parent.
func TestModifyDN_MoveToNewParent(t *testing.T) {
	engine := newTestStore(t)
	backend := engine.backend(nil)

	// Add an entry
	entry := storedUser("uid=alice,ou=users,dc=example,dc=com", "alice")
	engine.put(entry)

	// Add old parent
	oldParent := storage.NewEntry("ou=users,dc=example,dc=com")
	oldParent.SetStringAttribute("ou", "users")
	engine.put(oldParent)

	// Add new parent
	newParent := storage.NewEntry("ou=people,ou=users,dc=example,dc=com")
	newParent.SetStringAttribute("ou", "people")
	engine.put(newParent)

	req := &ModifyDNRequest{
		DN:           "uid=alice,ou=users,dc=example,dc=com",
		NewRDN:       "uid=alice",
		DeleteOldRDN: false,
		NewSuperior:  "ou=people,ou=users,dc=example,dc=com",
	}

	err := backend.ModifyDN(req)
	if err != nil {
		t.Fatalf("ModifyDN failed: %v", err)
	}

	// Verify old entry is gone
	if _, ok := engine.get("uid=alice,ou=users,dc=example,dc=com"); ok {
		t.Error("old entry should be deleted")
	}

	// Verify new entry exists
	newEntry, ok := engine.get("uid=alice,ou=people,ou=users,dc=example,dc=com")
	if !ok {
		t.Fatal("new entry should exist at new location")
	}

	// Verify DN is updated
	if newEntry.DN != "uid=alice,ou=people,ou=users,dc=example,dc=com" {
		t.Errorf("DN = %q, want %q", newEntry.DN, "uid=alice,ou=people,ou=users,dc=example,dc=com")
	}
}

// TestModifyDN_EntryNotFound tests error when entry doesn't exist.
func TestModifyDN_EntryNotFound(t *testing.T) {
	engine := newTestStore(t)
	backend := engine.backend(nil)

	req := &ModifyDNRequest{
		DN:           "uid=nonexistent,ou=users,dc=example,dc=com",
		NewRDN:       "uid=newname",
		DeleteOldRDN: true,
	}

	err := backend.ModifyDN(req)
	if err != ErrEntryNotFound {
		t.Errorf("expected ErrEntryNotFound, got %v", err)
	}
}

// TestModifyDN_NewDNAlreadyExists tests error when new DN already exists.
func TestModifyDN_NewDNAlreadyExists(t *testing.T) {
	engine := newTestStore(t)
	backend := engine.backend(nil)

	// Add the entry to rename
	entry := storedUser("uid=alice,ou=users,dc=example,dc=com", "alice")
	engine.put(entry)

	// Add parent
	parent := storage.NewEntry("ou=users,dc=example,dc=com")
	parent.SetStringAttribute("ou", "users")
	engine.put(parent)

	// Add an entry at the target DN
	existing := storage.NewEntry("uid=bob,ou=users,dc=example,dc=com")
	existing.SetStringAttribute("uid", "bob")
	engine.put(existing)

	req := &ModifyDNRequest{
		DN:           "uid=alice,ou=users,dc=example,dc=com",
		NewRDN:       "uid=bob",
		DeleteOldRDN: true,
	}

	err := backend.ModifyDN(req)
	if err != ErrEntryExists {
		t.Errorf("expected ErrEntryExists, got %v", err)
	}
}

// TestModifyDN_NewSuperiorNotFound tests error when new superior doesn't exist.
func TestModifyDN_NewSuperiorNotFound(t *testing.T) {
	engine := newTestStore(t)
	backend := engine.backend(nil)

	// Add the entry to move
	entry := storedUser("uid=alice,ou=users,dc=example,dc=com", "alice")
	engine.put(entry)

	req := &ModifyDNRequest{
		DN:           "uid=alice,ou=users,dc=example,dc=com",
		NewRDN:       "uid=alice",
		DeleteOldRDN: false,
		NewSuperior:  "ou=nonexistent,ou=users,dc=example,dc=com",
	}

	err := backend.ModifyDN(req)
	if err != ErrNewSuperiorNotFound {
		t.Errorf("expected ErrNewSuperiorNotFound, got %v", err)
	}
}

func TestModifyRejectsUserClassOutsideUsersOU(t *testing.T) {
	engine := newTestStore(t)
	backend := engine.backend(nil)

	const dn = "cn=printer,dc=example,dc=com"
	entry := storage.NewEntry(dn)
	entry.SetStringAttribute("objectclass", "device")
	entry.SetStringAttribute("cn", "printer")
	engine.put(entry)

	err := backend.Modify(dn, []Modification{
		{Type: ModAdd, Attribute: "objectclass", Values: []string{"posixAccount"}},
		{Type: ModAdd, Attribute: "uid", Values: []string{"printer"}},
		{Type: ModAdd, Attribute: "uidNumber", Values: []string{"1"}},
		{Type: ModAdd, Attribute: "gidNumber", Values: []string{"1"}},
		{Type: ModAdd, Attribute: "homeDirectory", Values: []string{"/"}},
	})
	if !errors.Is(err, ErrInvalidPlacement) {
		t.Fatalf("expected ErrInvalidPlacement, got %v", err)
	}
	stored, ok := engine.get(dn)
	if !ok || len(stored.GetAttribute("objectclass")) != 1 || len(stored.GetAttribute("uid")) != 0 {
		t.Errorf("the refused change stored %v", stored)
	}
}

func TestModifyDNRejectsMoveUserToGroupsOU(t *testing.T) {
	engine := newTestStore(t)
	backend := engine.backend(nil)

	entry := storedUser("uid=alice,ou=users,dc=example,dc=com", "alice")
	engine.put(entry)

	oldParent := storage.NewEntry("ou=users,dc=example,dc=com")
	oldParent.SetStringAttribute("ou", "users")
	engine.put(oldParent)

	newParent := storage.NewEntry("ou=groups,dc=example,dc=com")
	newParent.SetStringAttribute("ou", "groups")
	engine.put(newParent)

	req := &ModifyDNRequest{
		DN:           "uid=alice,ou=users,dc=example,dc=com",
		NewRDN:       "uid=alice",
		DeleteOldRDN: false,
		NewSuperior:  "ou=groups,dc=example,dc=com",
	}

	err := backend.ModifyDN(req)
	if !errors.Is(err, ErrInvalidPlacement) {
		t.Fatalf("expected ErrInvalidPlacement, got %v", err)
	}
}

// TestModifyDN_InvalidRequest tests validation errors.
func TestModifyDN_InvalidRequest(t *testing.T) {
	engine := newTestStore(t)
	backend := engine.backend(nil)

	tests := []struct {
		name    string
		req     *ModifyDNRequest
		wantErr error
	}{
		{
			name:    "nil request",
			req:     nil,
			wantErr: ErrInvalidEntry,
		},
		{
			name: "empty DN",
			req: &ModifyDNRequest{
				DN:           "",
				NewRDN:       "uid=newname",
				DeleteOldRDN: true,
			},
			wantErr: ErrInvalidDN,
		},
		{
			name: "empty new RDN",
			req: &ModifyDNRequest{
				DN:           "uid=alice,ou=users,dc=example,dc=com",
				NewRDN:       "",
				DeleteOldRDN: true,
			},
			wantErr: ErrInvalidDN,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			err := backend.ModifyDN(tt.req)
			if err != tt.wantErr {
				t.Errorf("ModifyDN() error = %v, wantErr %v", err, tt.wantErr)
			}
		})
	}
}

// TestModifyDN_DeleteOldRDN tests the DeleteOldRDN flag.
func TestModifyDN_DeleteOldRDN(t *testing.T) {
	engine := newTestStore(t)
	backend := engine.backend(nil)

	// Add an entry with uid attribute
	entry := storedUser("uid=alice,ou=users,dc=example,dc=com", "alice")
	entry.SetStringAttribute("cn", "Alice")
	engine.put(entry)

	// Add parent
	parent := storage.NewEntry("ou=users,dc=example,dc=com")
	parent.SetStringAttribute("ou", "users")
	engine.put(parent)

	req := &ModifyDNRequest{
		DN:           "uid=alice,ou=users,dc=example,dc=com",
		NewRDN:       "uid=alice2",
		DeleteOldRDN: true,
	}

	err := backend.ModifyDN(req)
	if err != nil {
		t.Fatalf("ModifyDN failed: %v", err)
	}

	// Verify new entry exists
	newEntry, ok := engine.get("uid=alice2,ou=users,dc=example,dc=com")
	if !ok {
		t.Fatal("new entry should exist")
	}

	// Verify new RDN attribute is added
	uidValues := newEntry.GetAttribute("uid")
	hasNewUID := false
	for _, v := range uidValues {
		if string(v) == "alice2" {
			hasNewUID = true
			break
		}
	}
	if !hasNewUID {
		t.Error("new uid attribute value should be present")
	}
}

// TestModifyDN_KeepOldRDN tests keeping the old RDN attribute.
func TestModifyDN_KeepOldRDN(t *testing.T) {
	engine := newTestStore(t)
	backend := engine.backend(nil)

	// Add an entry with uid attribute
	entry := storedUser("uid=alice,ou=users,dc=example,dc=com", "alice")
	entry.SetStringAttribute("cn", "Alice")
	engine.put(entry)

	// Add parent
	parent := storage.NewEntry("ou=users,dc=example,dc=com")
	parent.SetStringAttribute("ou", "users")
	engine.put(parent)

	req := &ModifyDNRequest{
		DN:           "uid=alice,ou=users,dc=example,dc=com",
		NewRDN:       "uid=alice2",
		DeleteOldRDN: false,
	}

	err := backend.ModifyDN(req)
	if err != nil {
		t.Fatalf("ModifyDN failed: %v", err)
	}

	// Verify new entry exists
	newEntry, ok := engine.get("uid=alice2,ou=users,dc=example,dc=com")
	if !ok {
		t.Fatal("new entry should exist")
	}

	// Verify both old and new uid values are present
	uidValues := newEntry.GetAttribute("uid")
	hasOldUID := false
	hasNewUID := false
	for _, v := range uidValues {
		if string(v) == "alice" {
			hasOldUID = true
		}
		if string(v) == "alice2" {
			hasNewUID = true
		}
	}
	if !hasOldUID {
		t.Error("old uid attribute value should be kept")
	}
	if !hasNewUID {
		t.Error("new uid attribute value should be present")
	}
}
