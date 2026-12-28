package raft

import (
	"errors"
	"fmt"
	"strings"
	"sync"

	"github.com/KilimcininKorOglu/oba/internal/logging"
	"github.com/KilimcininKorOglu/oba/internal/storage"
	"github.com/KilimcininKorOglu/oba/internal/storage/engine"
	"github.com/KilimcininKorOglu/oba/internal/storage/mvcc"
	"github.com/KilimcininKorOglu/oba/internal/storage/radix"
	"github.com/KilimcininKorOglu/oba/internal/storage/tx"
)

// ConfigApplier is the interface for applying config changes from Raft.
type ConfigApplier interface {
	ApplyFromRaft(section string, data map[string]string) error
	GetConfigSnapshot() ([]byte, error)
	RestoreConfigSnapshot(data []byte) error
}

// ACLApplier is the interface for applying ACL changes from Raft.
type ACLApplier interface {
	ApplyFullConfigFromRaft(rules []ACLRuleData, defaultPolicy string) error
	AddRuleFromRaft(rule *ACLRuleData, index int) error
	UpdateRuleFromRaft(rule *ACLRuleData, index int) error
	DeleteRuleFromRaft(index int) error
	SetDefaultPolicyFromRaft(policy string) error
	GetACLSnapshot() ([]byte, error)
	RestoreACLSnapshot(data []byte) error
}

// ObaDBStateMachine wraps ObaDB storage engine as a Raft state machine.
// Supports multiple databases (main LDAP and log database).
type ObaDBStateMachine struct {
	mainEngine    storage.StorageEngine
	logEngine     storage.StorageEngine
	configApplier ConfigApplier
	aclApplier    ACLApplier
	onLogStored   func(id uint64)
	mu            sync.Mutex
}

// NewObaDBStateMachine creates a new state machine wrapping ObaDB.
func NewObaDBStateMachine(engine storage.StorageEngine) *ObaDBStateMachine {
	return &ObaDBStateMachine{mainEngine: engine}
}

// ClearMainEngine clears all entries from the main engine.
// This is called on startup before replaying the Raft log.
func (sm *ObaDBStateMachine) ClearMainEngine() error {
	if sm.mainEngine == nil {
		return nil
	}

	// Prefer native engine reset when available.
	type allCleaner interface {
		ClearAll() error
	}
	if cleaner, ok := sm.mainEngine.(allCleaner); ok {
		return cleaner.ClearAll()
	}

	if err := deleteAllEntries(sm.mainEngine); err != nil {
		return err
	}

	type indexCleaner interface {
		ClearIndexes() error
	}
	if cleaner, ok := sm.mainEngine.(indexCleaner); ok {
		return cleaner.ClearIndexes()
	}
	return nil
}

// SetLogEngine sets the log database engine for multi-database support.
func (sm *ObaDBStateMachine) SetLogEngine(engine storage.StorageEngine) {
	sm.mu.Lock()
	defer sm.mu.Unlock()
	sm.logEngine = engine
}

// SetConfigApplier sets the config applier for config replication.
func (sm *ObaDBStateMachine) SetConfigApplier(applier ConfigApplier) {
	sm.mu.Lock()
	defer sm.mu.Unlock()
	sm.configApplier = applier
}

// SetACLApplier sets the ACL applier for ACL replication.
func (sm *ObaDBStateMachine) SetACLApplier(applier ACLApplier) {
	sm.mu.Lock()
	defer sm.mu.Unlock()
	sm.aclApplier = applier
}

// getEngine returns the engine for the given database ID. It returns nil for
// the log database when no log engine is set: log entries never go to the main
// database.
func (sm *ObaDBStateMachine) getEngine(dbID uint8) storage.StorageEngine {
	if dbID == DBLog {
		return sm.logEngine
	}
	return sm.mainEngine
}

// Apply applies a command to ObaDB.
func (sm *ObaDBStateMachine) Apply(cmd *Command) error {
	sm.mu.Lock()
	defer sm.mu.Unlock()

	switch cmd.Type {
	case CmdPut, CmdDelete, CmdModifyDN:
		return sm.applyLDAPCommand(cmd)
	case CmdConfigUpdate:
		return sm.applyConfigCommand(cmd)
	case CmdACLFullUpdate, CmdACLAddRule, CmdACLUpdateRule, CmdACLDeleteRule, CmdACLSetDefault:
		return sm.applyACLCommand(cmd)
	default:
		return fmt.Errorf("unknown command type: %d", cmd.Type)
	}
}

// applyLDAPCommand applies LDAP operations (Put, Delete, ModifyDN).
func (sm *ObaDBStateMachine) applyLDAPCommand(cmd *Command) error {
	db := sm.getEngine(cmd.DatabaseID)
	if db == nil {
		// Skip if engine not available (e.g., log engine not set yet)
		return nil
	}
	if cmd.DatabaseID == DBLog {
		return sm.applyLogCommand(db, cmd)
	}

	switch cmd.Type {
	case CmdPut:
		return applyPut(db, cmd)
	case CmdDelete:
		return applyDelete(db, cmd)
	default:
		return applyModifyDN(db, cmd)
	}
}

func applyPut(db storage.StorageEngine, cmd *Command) error {
	entry, err := deserializeEntry(cmd.EntryData)
	if err != nil {
		return err
	}
	return storage.Update(db, func(tx any) error {
		// A replay finds entries it already wrote.
		existing, err := db.Get(tx, entry.DN)
		if err == nil && entriesEqual(existing, entry) {
			return NewApplyResultError(ApplyResultIdempotent, nil)
		}
		return classifyPutApplyError(db.Put(tx, entry))
	})
}

// applyLogCommand stores a log entry, or drops all log entries up to the one
// that the command names.
func (sm *ObaDBStateMachine) applyLogCommand(db storage.StorageEngine, cmd *Command) error {
	if cmd.Type == CmdDelete {
		return logging.Clear(db, logging.EntryID(cmd.DN))
	}
	entry, err := deserializeEntry(cmd.EntryData)
	if err != nil {
		return err
	}
	err = storage.Update(db, func(tx any) error {
		stored, err := logging.StoreReplicated(db, tx, entry)
		if err == nil && !stored {
			return NewApplyResultError(ApplyResultIdempotent, nil)
		}
		return classifyPutApplyError(err)
	})
	if err == nil && sm.onLogStored != nil {
		sm.onLogStored(logging.EntryID(entry.DN))
	}
	return err
}

// DropLogs deletes the log entries up to the ID upTo on this node.
func (sm *ObaDBStateMachine) DropLogs(upTo uint64) error {
	sm.mu.Lock()
	defer sm.mu.Unlock()
	if sm.logEngine == nil {
		return nil
	}
	return logging.Drop(sm.logEngine, upTo)
}

func applyDelete(db storage.StorageEngine, cmd *Command) error {
	return storage.Update(db, func(tx any) error {
		return classifyDeleteApplyError(db.Delete(tx, cmd.DN))
	})
}

// applyModifyDN deletes the entry at the old DN and puts the new entry.
func applyModifyDN(db storage.StorageEngine, cmd *Command) error {
	entry, err := deserializeEntry(cmd.EntryData)
	if err != nil {
		return err
	}
	// Normalize oldDN to match storage format (lowercase)
	oldDN := strings.ToLower(strings.TrimSpace(cmd.OldDN))

	return storage.Update(db, func(tx any) error {
		// A replay finds the old entry already deleted. Any other failure would
		// leave the entry under both DNs.
		err := classifyDeleteApplyError(db.Delete(tx, oldDN))
		if err != nil && ApplyResultFromError(err) != ApplyResultIdempotent {
			return err
		}
		return classifyPutApplyError(db.Put(tx, entry))
	})
}

func classifyPutApplyError(err error) error {
	if err == nil {
		return nil
	}
	switch {
	case errors.Is(err, engine.ErrUIDNotUnique):
		return NewApplyResultError(ApplyResultRejectConflict, err)
	case errors.Is(err, engine.ErrEntryExists):
		return NewApplyResultError(ApplyResultRejectConflict, err)
	case errors.Is(err, tx.ErrWriteConflict):
		return NewApplyResultError(ApplyResultRejectConflict, err)
	case errors.Is(err, radix.ErrTooManyNodes):
		return NewApplyResultError(ApplyResultRejectConflict, err)
	default:
		return err
	}
}

func classifyDeleteApplyError(err error) error {
	if err == nil {
		return nil
	}
	switch {
	case errors.Is(err, engine.ErrEntryNotFound):
		return NewApplyResultError(ApplyResultIdempotent, err)
	case errors.Is(err, mvcc.ErrVersionDeleted):
		return NewApplyResultError(ApplyResultIdempotent, err)
	case errors.Is(err, tx.ErrWriteConflict):
		return NewApplyResultError(ApplyResultRejectConflict, err)
	default:
		return err
	}
}

// applyConfigCommand applies config update commands.
func (sm *ObaDBStateMachine) applyConfigCommand(cmd *Command) error {
	if sm.configApplier == nil {
		return nil // Config applier not set, skip
	}

	configCmd, err := DeserializeConfigCommand(cmd.ConfigData)
	if err != nil {
		return fmt.Errorf("failed to deserialize config command: %w", err)
	}

	return rejectInvalidChange(sm.configApplier.ApplyFromRaft(configCmd.Section, configCmd.Data))
}

// rejectInvalidChange marks the error of a config or ACL change as a rejection.
// The error comes from the content of the command, so every node refuses the same
// command. As a fatal error it would stop every node again at each replay.
func rejectInvalidChange(err error) error {
	if err == nil {
		return nil
	}
	return NewApplyResultError(ApplyResultRejectConflict, err)
}

// applyACLCommand applies ACL update commands.
func (sm *ObaDBStateMachine) applyACLCommand(cmd *Command) error {
	if sm.aclApplier == nil {
		return nil // ACL applier not set, skip
	}

	aclCmd, err := DeserializeACLCommand(cmd.ACLData)
	if err != nil {
		return fmt.Errorf("failed to deserialize ACL command: %w", err)
	}

	return rejectInvalidChange(sm.applyACLChange(cmd.Type, aclCmd))
}

func (sm *ObaDBStateMachine) applyACLChange(cmdType uint8, aclCmd *ACLCommand) error {
	switch cmdType {
	case CmdACLFullUpdate:
		return sm.aclApplier.ApplyFullConfigFromRaft(aclCmd.Rules, aclCmd.DefaultPolicy)
	case CmdACLAddRule:
		return sm.aclApplier.AddRuleFromRaft(aclCmd.Rule, aclCmd.RuleIndex)
	case CmdACLUpdateRule:
		return sm.aclApplier.UpdateRuleFromRaft(aclCmd.Rule, aclCmd.RuleIndex)
	case CmdACLDeleteRule:
		return sm.aclApplier.DeleteRuleFromRaft(aclCmd.RuleIndex)
	case CmdACLSetDefault:
		return sm.aclApplier.SetDefaultPolicyFromRaft(aclCmd.DefaultPolicy)
	}

	return nil
}
