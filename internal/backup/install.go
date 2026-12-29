package backup

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"

	"github.com/KilimcininKorOglu/oba/internal/fsutil"
	"github.com/KilimcininKorOglu/oba/internal/replica"
)

// ErrDatabaseExists is returned when a restore would mix with present data.
var ErrDatabaseExists = errors.New("the data directory already holds a database")

// CheckNoDatabase returns ErrDatabaseExists when the directory holds files of a
// database. The directory itself can be missing.
func CheckNoDatabase(dataDir string) error {
	for _, name := range append(slices.Clone(StorageFiles), replica.LogFileName) {
		path := filepath.Join(dataDir, name)
		_, err := os.Lstat(path)
		if err == nil {
			return fmt.Errorf("%w: %s", ErrDatabaseExists, path)
		}
		if !errors.Is(err, os.ErrNotExist) {
			return err
		}
	}
	return nil
}

// InstallDatabase moves the closed database in the directory from into dataDir, which
// holds none. Both are on one file system. The next start makes it the data of a new
// server, as after every restore. A failed call leaves dataDir without a database.
func InstallDatabase(from, dataDir string) (err error) {
	if err := CheckNoDatabase(dataDir); err != nil {
		return err
	}
	if err := fsutil.WriteFile(markPath(dataDir)); err != nil {
		return err
	}
	placed := []string{markPath(dataDir)}
	defer func() {
		if err == nil {
			return
		}
		for _, path := range placed {
			err = errors.Join(err, os.Remove(path))
		}
	}()
	for _, name := range StorageFiles {
		path := filepath.Join(dataDir, name)
		if err := fsutil.Rename(filepath.Join(from, name), path); err != nil {
			return err
		}
		placed = append(placed, path)
	}
	return nil
}
