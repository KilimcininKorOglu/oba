package raft

import (
	"bytes"
	"encoding/binary"
	"errors"
	"sync"
	"testing"

	"github.com/KilimcininKorOglu/oba/internal/storage"
	"github.com/KilimcininKorOglu/oba/internal/storage/engine"
	"github.com/KilimcininKorOglu/oba/internal/storage/mvcc"
	"github.com/KilimcininKorOglu/oba/internal/storage/radix"
	"github.com/KilimcininKorOglu/oba/internal/storage/tx"
)

func TestClassifyPutApplyError(t *testing.T) {
	tests := []struct {
		name string
		err  error
		want ApplyResult
	}{
		{name: "uid conflict", err: engine.ErrUIDNotUnique, want: ApplyResultRejectConflict},
		{name: "entry exists", err: engine.ErrEntryExists, want: ApplyResultRejectConflict},
		{name: "write conflict", err: tx.ErrWriteConflict, want: ApplyResultRejectConflict},
		{name: "radix full", err: radix.ErrTooManyNodes, want: ApplyResultRejectConflict},
		{name: "fatal unknown", err: errors.New("boom"), want: ApplyResultFatal},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got := ApplyResultFromError(classifyPutApplyError(tt.err))
			if got != tt.want {
				t.Fatalf("got %v want %v", got, tt.want)
			}
		})
	}
}

func TestClassifyDeleteApplyError(t *testing.T) {
	tests := []struct {
		name string
		err  error
		want ApplyResult
	}{
		{name: "entry not found", err: engine.ErrEntryNotFound, want: ApplyResultIdempotent},
		{name: "version deleted", err: mvcc.ErrVersionDeleted, want: ApplyResultIdempotent},
		{name: "write conflict", err: tx.ErrWriteConflict, want: ApplyResultRejectConflict},
		{name: "fatal unknown", err: errors.New("boom"), want: ApplyResultFatal},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got := ApplyResultFromError(classifyDeleteApplyError(tt.err))
			if got != tt.want {
				t.Fatalf("got %v want %v", got, tt.want)
			}
		})
	}
}

// encodeEntry serializes an entry that fits the format.
func encodeEntry(t *testing.T, entry *storage.Entry) []byte {
	t.Helper()
	data, err := serializeEntry(entry)
	if err != nil {
		t.Fatalf("serializeEntry failed: %v", err)
	}
	return data
}

func TestSerializeDeserializeEntry(t *testing.T) {
	entry := storage.NewEntry("cn=test,dc=example,dc=com")
	entry.SetStringAttribute("cn", "test")
	entry.SetStringAttribute("objectclass", "person", "top")
	entry.SetAttribute("mail", [][]byte{[]byte("test@example.com")})

	// Serialize
	data := encodeEntry(t, entry)

	// Deserialize
	restored, err := deserializeEntry(data)
	if err != nil {
		t.Fatalf("deserializeEntry failed: %v", err)
	}

	// Verify DN
	if restored.DN != entry.DN {
		t.Errorf("DN mismatch: got %s, want %s", restored.DN, entry.DN)
	}

	// Verify attributes
	if len(restored.Attributes) != len(entry.Attributes) {
		t.Errorf("Attribute count mismatch: got %d, want %d", len(restored.Attributes), len(entry.Attributes))
	}

	// Check cn
	cn := restored.GetAttribute("cn")
	if len(cn) != 1 || string(cn[0]) != "test" {
		t.Errorf("cn attribute mismatch")
	}

	// Check objectclass
	oc := restored.GetAttribute("objectclass")
	if len(oc) != 2 {
		t.Errorf("objectclass should have 2 values")
	}

	// Check mail
	mail := restored.GetAttribute("mail")
	if len(mail) != 1 || string(mail[0]) != "test@example.com" {
		t.Errorf("mail attribute mismatch")
	}
}

func TestSerializeDeserializeEmptyEntry(t *testing.T) {
	entry := storage.NewEntry("dc=example,dc=com")

	data := encodeEntry(t, entry)
	restored, err := deserializeEntry(data)
	if err != nil {
		t.Fatalf("deserializeEntry failed: %v", err)
	}

	if restored.DN != entry.DN {
		t.Errorf("DN mismatch")
	}
	if len(restored.Attributes) != 0 {
		t.Errorf("Should have no attributes")
	}
}

func TestDeserializeEntryCorrupted(t *testing.T) {
	// Empty data
	_, err := deserializeEntry(nil)
	if err != ErrLogCorrupted {
		t.Errorf("Expected ErrLogCorrupted for nil data")
	}

	_, err = deserializeEntry([]byte{})
	if err != ErrLogCorrupted {
		t.Errorf("Expected ErrLogCorrupted for empty data")
	}

	// Truncated data
	_, err = deserializeEntry([]byte{0x05, 0x00}) // DN length but no DN
	if err != ErrLogCorrupted {
		t.Errorf("Expected ErrLogCorrupted for truncated data")
	}
}

func TestCreatePutCommand(t *testing.T) {
	entry := storage.NewEntry("cn=user,dc=example,dc=com")
	entry.SetStringAttribute("cn", "user")

	cmd, err := CreatePutCommand(entry)
	if err != nil {
		t.Fatalf("CreatePutCommand failed: %v", err)
	}

	if cmd.Type != CmdPut {
		t.Errorf("Type should be CmdPut")
	}
	if cmd.DN != entry.DN {
		t.Errorf("DN mismatch")
	}
	if len(cmd.EntryData) == 0 {
		t.Errorf("EntryData should not be empty")
	}

	// Verify entry can be deserialized
	restored, err := deserializeEntry(cmd.EntryData)
	if err != nil {
		t.Fatalf("deserializeEntry failed: %v", err)
	}
	if restored.DN != entry.DN {
		t.Errorf("Restored DN mismatch")
	}
}

func TestCreateDeleteCommand(t *testing.T) {
	cmd := CreateDeleteCommand("cn=todelete,dc=example,dc=com")

	if cmd.Type != CmdDelete {
		t.Errorf("Type should be CmdDelete")
	}
	if cmd.DN != "cn=todelete,dc=example,dc=com" {
		t.Errorf("DN mismatch")
	}
}

func TestCreateModifyDNCommand(t *testing.T) {
	newEntry := storage.NewEntry("cn=newname,dc=example,dc=com")
	newEntry.SetStringAttribute("cn", "newname")

	cmd, err := CreateModifyDNCommand("cn=oldname,dc=example,dc=com", newEntry)
	if err != nil {
		t.Fatalf("CreateModifyDNCommand failed: %v", err)
	}

	if cmd.Type != CmdModifyDN {
		t.Errorf("Type should be CmdModifyDN")
	}
	if cmd.OldDN != "cn=oldname,dc=example,dc=com" {
		t.Errorf("OldDN mismatch")
	}
	if cmd.DN != newEntry.DN {
		t.Errorf("DN mismatch")
	}
}

// MockStorageEngine implements storage.StorageEngine for testing.
type MockStorageEngine struct {
	mu      sync.RWMutex
	entries map[string]*storage.Entry
}

func NewMockStorageEngine() *MockStorageEngine {
	return &MockStorageEngine{
		entries: make(map[string]*storage.Entry),
	}
}

func (m *MockStorageEngine) Begin() (interface{}, error) {
	return "tx", nil
}

func (m *MockStorageEngine) Commit(tx interface{}) error {
	return nil
}

func (m *MockStorageEngine) Rollback(tx interface{}) error {
	return nil
}

func (m *MockStorageEngine) Get(tx interface{}, dn string) (*storage.Entry, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()
	if entry, ok := m.entries[dn]; ok {
		return entry.Clone(), nil
	}
	return nil, nil
}

func (m *MockStorageEngine) Put(tx interface{}, entry *storage.Entry) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.entries[entry.DN] = entry.Clone()
	return nil
}

func (m *MockStorageEngine) Delete(tx interface{}, dn string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	delete(m.entries, dn)
	return nil
}

func (m *MockStorageEngine) HasChildren(tx interface{}, dn string) (bool, error) {
	return false, nil
}

func (m *MockStorageEngine) SearchByDN(tx interface{}, baseDN string, scope storage.Scope) storage.Iterator {
	return &mockIterator{entries: m.getAllEntries()}
}

func (m *MockStorageEngine) SearchByFilter(tx interface{}, baseDN string, f interface{}) storage.Iterator {
	return &mockIterator{entries: m.getAllEntries()}
}

func (m *MockStorageEngine) getAllEntries() []*storage.Entry {
	m.mu.RLock()
	defer m.mu.RUnlock()
	entries := make([]*storage.Entry, 0, len(m.entries))
	for _, e := range m.entries {
		entries = append(entries, e.Clone())
	}
	return entries
}

// HasEntry checks if an entry exists (thread-safe for tests).
func (m *MockStorageEngine) HasEntry(dn string) bool {
	m.mu.RLock()
	defer m.mu.RUnlock()
	_, ok := m.entries[dn]
	return ok
}

func (m *MockStorageEngine) CreateIndex(attribute string, indexType storage.IndexType) error {
	return nil
}

func (m *MockStorageEngine) DropIndex(attribute string) error {
	return nil
}

func (m *MockStorageEngine) Checkpoint() error {
	return nil
}

func (m *MockStorageEngine) Compact() error {
	return nil
}

func (m *MockStorageEngine) ClearIndexes() error {
	return nil
}

func (m *MockStorageEngine) Stats() *storage.EngineStats {
	return &storage.EngineStats{EntryCount: uint64(len(m.entries))}
}

func (m *MockStorageEngine) Close() error {
	return nil
}

type mockIterator struct {
	entries []*storage.Entry
	index   int
	err     error
}

func (i *mockIterator) Next() bool {
	if i.index < len(i.entries) {
		i.index++
		return true
	}
	return false
}

func (i *mockIterator) Entry() *storage.Entry {
	if i.index > 0 && i.index <= len(i.entries) {
		return i.entries[i.index-1]
	}
	return nil
}

func (i *mockIterator) Error() error {
	return i.err
}

func (i *mockIterator) Close() {}

func TestObaDBStateMachineApply(t *testing.T) {
	engine := NewMockStorageEngine()
	sm := NewObaDBStateMachine(engine)

	// Test Put
	entry := storage.NewEntry("cn=test,dc=example,dc=com")
	entry.SetStringAttribute("cn", "test")

	cmd, err := CreatePutCommand(entry)
	if err != nil {
		t.Fatalf("CreatePutCommand failed: %v", err)
	}
	if err := sm.Apply(cmd); err != nil {
		t.Fatalf("Apply Put failed: %v", err)
	}

	// Verify entry was stored
	if _, ok := engine.entries["cn=test,dc=example,dc=com"]; !ok {
		t.Error("Entry should be stored")
	}

	// Test Delete
	deleteCmd := CreateDeleteCommand("cn=test,dc=example,dc=com")
	if err := sm.Apply(deleteCmd); err != nil {
		t.Fatalf("Apply Delete failed: %v", err)
	}

	// Verify entry was deleted
	if _, ok := engine.entries["cn=test,dc=example,dc=com"]; ok {
		t.Error("Entry should be deleted")
	}
}

func TestObaDBStateMachineSnapshot(t *testing.T) {
	engine := NewMockStorageEngine()
	sm := NewObaDBStateMachine(engine)

	// Add some entries
	entry1 := storage.NewEntry("dc=example,dc=com")
	entry1.SetStringAttribute("dc", "example")
	engine.entries[entry1.DN] = entry1

	entry2 := storage.NewEntry("cn=user,dc=example,dc=com")
	entry2.SetStringAttribute("cn", "user")
	engine.entries[entry2.DN] = entry2

	// Create snapshot
	data, err := sm.Snapshot()
	if err != nil {
		t.Fatalf("Snapshot failed: %v", err)
	}

	if len(data) == 0 {
		t.Error("Snapshot should not be empty")
	}

	// Verify snapshot format: [version:1][mainLen:4][mainData][logLen:4][logData][configLen:4][configData][aclLen:4][aclData]
	reader := bytes.NewReader(data)

	// Read version
	var version uint8
	if err := binary.Read(reader, binary.LittleEndian, &version); err != nil {
		t.Fatalf("Failed to read version: %v", err)
	}
	if version != 2 {
		t.Errorf("Expected version 2, got %d", version)
	}

	// Read main database length
	var mainLen uint32
	if err := binary.Read(reader, binary.LittleEndian, &mainLen); err != nil {
		t.Fatalf("Failed to read mainLen: %v", err)
	}

	// Read main database data
	mainData := make([]byte, mainLen)
	if _, err := reader.Read(mainData); err != nil {
		t.Fatalf("Failed to read mainData: %v", err)
	}

	// Parse main database entry count
	mainReader := bytes.NewReader(mainData)
	var count uint32
	if err := binary.Read(mainReader, binary.LittleEndian, &count); err != nil {
		t.Fatalf("Failed to read count: %v", err)
	}
	if count != 2 {
		t.Errorf("Snapshot should contain 2 entries, got %d", count)
	}
}

func TestObaDBStateMachineRestore(t *testing.T) {
	engine1 := NewMockStorageEngine()
	sm1 := NewObaDBStateMachine(engine1)

	// Add entries to first engine
	entry1 := storage.NewEntry("dc=example,dc=com")
	entry1.SetStringAttribute("dc", "example")
	engine1.entries[entry1.DN] = entry1

	entry2 := storage.NewEntry("cn=user,dc=example,dc=com")
	entry2.SetStringAttribute("cn", "user")
	engine1.entries[entry2.DN] = entry2

	// Create snapshot
	data, err := sm1.Snapshot()
	if err != nil {
		t.Fatalf("Snapshot failed: %v", err)
	}

	// Restore to new engine
	engine2 := NewMockStorageEngine()
	sm2 := NewObaDBStateMachine(engine2)

	if err := sm2.Restore(data); err != nil {
		t.Fatalf("Restore failed: %v", err)
	}

	// Verify entries were restored
	if len(engine2.entries) != 2 {
		t.Errorf("Should have 2 entries, got %d", len(engine2.entries))
	}
}

func TestObaDBStateMachineRestoreEmpty(t *testing.T) {
	engine := NewMockStorageEngine()
	sm := NewObaDBStateMachine(engine)

	// Restore empty data should succeed
	if err := sm.Restore(nil); err != nil {
		t.Errorf("Restore nil should succeed: %v", err)
	}

	if err := sm.Restore([]byte{}); err != nil {
		t.Errorf("Restore empty should succeed: %v", err)
	}
}

// TestRestoreOldFormatSnapshot verifies that a version-1 snapshot, which has no
// version byte and starts with the length of the main database, is restored.
func TestRestoreOldFormatSnapshot(t *testing.T) {
	entry := storage.NewEntry("dc=example,dc=com")
	entry.SetStringAttribute("dc", "example")
	entryData := encodeEntry(t, entry)

	// Engine-level data: [count:4][entryLen:4][entryData]
	engineData := binary.LittleEndian.AppendUint32(nil, 1)
	engineData = binary.LittleEndian.AppendUint32(engineData, uint32(len(entryData)))
	engineData = append(engineData, entryData...)

	snapshot := binary.LittleEndian.AppendUint32(nil, uint32(len(engineData)))
	snapshot = append(snapshot, engineData...)

	eng := NewMockStorageEngine()
	if err := NewObaDBStateMachine(eng).Restore(snapshot); err != nil {
		t.Fatalf("Restore failed: %v", err)
	}
	if !eng.HasEntry(entry.DN) {
		t.Error("Entry should be restored")
	}
}

// TestRestoreInvalidVersionFallback verifies that a snapshot with an unknown version byte is
// refused and leaves the database as it was.
func TestRestoreInvalidVersionFallback(t *testing.T) {
	// Create a valid version-2 snapshot from a real state machine
	eng1 := NewMockStorageEngine()
	sm1 := NewObaDBStateMachine(eng1)

	entry := storage.NewEntry("dc=test,dc=com")
	entry.SetStringAttribute("dc", "test")
	eng1.entries[entry.DN] = entry

	data, err := sm1.Snapshot()
	if err != nil {
		t.Fatalf("Snapshot failed: %v", err)
	}

	// Corrupt the version byte to a value > currentSnapshotVersion
	if len(data) > 0 {
		data[0] = 255 // Invalid version
	}

	eng2 := NewMockStorageEngine()
	eng2.entries["dc=kept"] = storage.NewEntry("dc=kept")
	sm2 := NewObaDBStateMachine(eng2)

	if err := sm2.Restore(data); err == nil {
		t.Error("Restore should refuse the snapshot")
	}
	if len(eng2.entries) != 1 || !eng2.HasEntry("dc=kept") {
		t.Errorf("entries = %v, want only dc=kept", eng2.entries)
	}
}

// TestSnapshotVersionConstant verifies the snapshot version constant matches expected value.
func TestSnapshotVersionConstant(t *testing.T) {
	if currentSnapshotVersion != 2 {
		t.Errorf("currentSnapshotVersion = %d, want 2", currentSnapshotVersion)
	}
}
