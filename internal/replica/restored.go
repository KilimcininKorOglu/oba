package replica

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"

	"github.com/KilimcininKorOglu/oba/internal/storage"
	"github.com/KilimcininKorOglu/oba/internal/storage/engine"
)

// RestoredFileName is the name of the file that marks a data directory whose
// database comes from a backup. The log in the directory belongs to the data from
// before the restore, so the next start creates a new one.
const RestoredFileName = "restored"

// startOver makes a restored database the data of a new server without other
// members. It tells if the data comes from a backup. The caller starts the node
// and then calls finishRestore.
func startOver(db *engine.ObaDB, dir string) (restored bool, err error) {
	if _, err := os.Stat(filepath.Join(dir, RestoredFileName)); errors.Is(err, os.ErrNotExist) {
		return false, nil
	} else if err != nil {
		return false, err
	}
	for _, name := range []string{LogFileName, IdentityFileName} {
		if err := os.Remove(filepath.Join(dir, name)); err != nil && !errors.Is(err, os.ErrNotExist) {
			return true, fmt.Errorf("remove what is from before the restore: %w", err)
		}
	}
	if err := forgetLog(db); err != nil {
		return true, fmt.Errorf("prepare the restored database: %w", err)
	}
	return true, nil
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

// forgetLog removes what ties the data to its old log and its old members.
func forgetLog(db *engine.ObaDB) error {
	names := []string{positionName, membersName, setPrefix + recordName}
	requests, err := db.Values(requestPrefix)
	if err != nil {
		return err
	}
	for name := range requests {
		names = append(names, name)
	}
	return storage.Update(db, func(tx any) error {
		for _, name := range names {
			if err := db.DeleteValue(tx, name); err != nil {
				return err
			}
		}
		return nil
	})
}
