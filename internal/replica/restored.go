package replica

import (
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"os"
	"path/filepath"
	"slices"

	"github.com/KilimcininKorOglu/oba/internal/consensus"
	"github.com/KilimcininKorOglu/oba/internal/storage"
	"github.com/KilimcininKorOglu/oba/internal/storage/engine"
	"github.com/KilimcininKorOglu/oba/internal/wire"
)

// RestoredFileName is the name of the file that marks a data directory whose
// database comes from a backup. The log in the directory belongs to the data from
// before the restore, so the next start creates a new one.
const RestoredFileName = "restored"

// restoreGap is how far the log of restored data starts after the position of the
// backup. A new server has a few entries of its own when its configuration names
// the first members. With the gap, none of them can have the index and the term of
// an entry in this log, so the server cannot take them for the same.
const restoreGap = 1000

// startOver makes a restored database the data of a new server whose only member
// is self. It does nothing for other data. The new log starts after the restored
// data, so a server that joins later cannot build the data from the log alone and
// gets all of it. The caller starts the node and then calls finishRestore.
func startOver(db *engine.ObaDB, dir string, self consensus.Member) error {
	if _, err := os.Stat(filepath.Join(dir, RestoredFileName)); errors.Is(err, os.ErrNotExist) {
		return nil
	} else if err != nil {
		return err
	}
	if err := os.Remove(filepath.Join(dir, IdentityFileName)); err != nil && !errors.Is(err, os.ErrNotExist) {
		return fmt.Errorf("remove what is from before the restore: %w", err)
	}
	members := consensus.Members{self}
	position, err := leaveLog(db, members)
	if err != nil {
		return fmt.Errorf("prepare the restored database: %w", err)
	}
	log, err := consensus.CreateLog(filepath.Join(dir, LogFileName), &consensus.Stored{
		HardState: consensus.HardState{Term: position.Term},
		Base:      position,
		Members:   members,
	})
	if err != nil {
		return fmt.Errorf("create the log of the restored database: %w", err)
	}
	return log.Close()
}

// finishRestore removes the mark of a restore. A start that ends before it is
// done again from the beginning.
func finishRestore(dir string) error {
	err := os.Remove(filepath.Join(dir, RestoredFileName))
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	return err
}

// leaveLog removes what ties the data to its old log and its old members, and
// returns the position after which the new log starts.
func leaveLog(db *engine.ObaDB, members consensus.Members) (consensus.Position, error) {
	position, _, err := readState(func(name string) ([]byte, bool, error) { return db.Value(nil, name) })
	if err != nil {
		return position, err
	}
	position.Index += restoreGap
	position.Term += restoreGap

	names := []string{setPrefix + recordName}
	requests, err := db.Values(requestPrefix)
	if err != nil {
		return position, err
	}
	changes, err := db.Values(changePrefix)
	if err != nil {
		return position, err
	}
	for _, stored := range []map[string][]byte{requests, changes} {
		names = slices.AppendSeq(names, maps.Keys(stored))
	}
	origin, err := newRequestID() // Positions from before the restore mean nothing now.
	if err != nil {
		return position, err
	}
	data, err := json.Marshal(members)
	if err != nil {
		return position, err
	}
	w := &wire.Writer{}
	w.Uint(position.Index)
	w.Uint(position.Term)
	return position, storage.Update(db, func(tx any) error {
		for _, name := range names {
			if err := db.DeleteValue(tx, name); err != nil {
				return err
			}
		}
		restored := History{Origin: origin, start: position.Index}
		return errors.Join(db.SetValue(tx, positionName, w.Data()), db.SetValue(tx, membersName, data),
			storeHistory(db, tx, restored, nil, changedBy{}))
	})
}
