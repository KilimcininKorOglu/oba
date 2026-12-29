package main

import (
	"fmt"
	"os"
	"path/filepath"
	"testing"

	"github.com/KilimcininKorOglu/oba/internal/logging"
	"github.com/KilimcininKorOglu/oba/internal/testutil"
)

// docs/configuration.md, Persistent Log Storage: a server applies maxAge and
// retainDays itself, first at its start. Nobody has to call the REST API.
func TestServerAppliesLogRetention(t *testing.T) {
	l := startLiveServer(t)
	l.stop()

	dir := t.TempDir()
	db, archives := filepath.Join(dir, "log"), filepath.Join(dir, "archive")
	store := testutil.Must(logging.NewLogStore(logging.LogStoreConfig{Enabled: true, DBPath: db, ArchiveDir: archives}))(t)
	testutil.NoError(t, store.Write("error", "written before the start", "test", "", "", nil))
	testutil.NoError(t, store.Close())
	expired := filepath.Join(archives, "logs_20200101_000000_20200102_000000.json")
	testutil.NoError(t, os.WriteFile(expired, nil, 0o600))

	l.editFile("logging:\n", fmt.Sprintf(`logging:
  store:
    enabled: true
    dbPath: %q
    archiveDir: %q
    maxAge: 1ms
    retainDays: 30
`, db, archives))
	l.start()

	waitFor(t, "the old archive is gone and the old entry is in a new one", func() bool {
		files := testutil.Must(l.logger.GetStore().ListArchives())(t)
		return len(files) == 1 && files[0].Name != filepath.Base(expired) && files[0].Count == 1
	})
}
