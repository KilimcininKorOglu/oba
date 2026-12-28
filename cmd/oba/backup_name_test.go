package main

import (
	"regexp"
	"testing"
)

// docs/backup-restore.md: the timestamp is added automatically, so a daily
// backup job does not overwrite the backup of the day before.
func TestBackupNameHoldsATimestamp(t *testing.T) {
	for output, want := range map[string]string{
		"/backup/oba.bak":                 `^/backup/oba-\d{8}-\d{6}\.bak$`,
		"/backup/oba":                     `^/backup/oba-\d{8}-\d{6}\.bak$`,
		"":                                `^oba-backup-\d{8}-\d{6}\.bak$`,
		"/backup/oba-20260220-131025.bak": `^/backup/oba-20260220-131025\.bak$`,
		"/20260220/oba.bak":               `^/20260220/oba-\d{8}-\d{6}\.bak$`,
	} {
		if got := generateBackupFilename(output); !regexp.MustCompile(want).MatchString(got) {
			t.Errorf("name for %q = %q, want %s", output, got, want)
		}
	}
}
