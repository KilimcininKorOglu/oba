package replica

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"

	"github.com/KilimcininKorOglu/oba/internal/consensus"
	"github.com/KilimcininKorOglu/oba/internal/storage"
	"github.com/KilimcininKorOglu/oba/internal/storage/engine"
	"github.com/KilimcininKorOglu/oba/internal/wire"
)

// RestoredFileName is the name of the file that marks a data directory whose
// database comes from a backup. The log in the directory belongs to the data from
// before the restore, so the next start creates a new one.
const RestoredFileName = "restored"

// restoredPosition is the position of restored data. The new log starts after it,
// so a server that joins later cannot build the data from the log alone and gets
// all of it.
var restoredPosition = consensus.Position{Index: 1, Term: 1}

// startOver makes a restored database the data of a new server whose only member
// is self. It does nothing for other data. The caller starts the node and then
// calls finishRestore.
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
	if err := leaveLog(db, members); err != nil {
		return fmt.Errorf("prepare the restored database: %w", err)
	}
	log, err := consensus.CreateLog(filepath.Join(dir, LogFileName), &consensus.Stored{
		HardState: consensus.HardState{Term: restoredPosition.Term},
		Base:      restoredPosition,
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
// makes it the start of a new log.
func leaveLog(db *engine.ObaDB, members consensus.Members) error {
	names := []string{setPrefix + recordName}
	requests, err := db.Values(requestPrefix)
	if err != nil {
		return err
	}
	for name := range requests {
		names = append(names, name)
	}
	data, err := json.Marshal(members)
	if err != nil {
		return err
	}
	position := &wire.Writer{}
	position.Uint(restoredPosition.Index)
	position.Uint(restoredPosition.Term)
	return storage.Update(db, func(tx any) error {
		for _, name := range names {
			if err := db.DeleteValue(tx, name); err != nil {
				return err
			}
		}
		return errors.Join(db.SetValue(tx, positionName, position.Data()), db.SetValue(tx, membersName, data))
	})
}
