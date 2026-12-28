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

// startOver makes a restored database the data of a new single server. The mark
// goes last, so a start after a crash does the rest.
func startOver(db *engine.ObaDB, dir string) error {
	mark := filepath.Join(dir, RestoredFileName)
	if _, err := os.Stat(mark); errors.Is(err, os.ErrNotExist) {
		return nil
	} else if err != nil {
		return err
	}
	if err := os.Remove(filepath.Join(dir, LogFileName)); err != nil && !errors.Is(err, os.ErrNotExist) {
		return fmt.Errorf("remove the log from before the restore: %w", err)
	}
	if err := forgetLog(db); err != nil {
		return fmt.Errorf("prepare the restored database: %w", err)
	}
	return os.Remove(mark)
}

// forgetLog removes what ties the data to its old log and its old members.
func forgetLog(db *engine.ObaDB) error {
	names := []string{positionName, membersName}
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
