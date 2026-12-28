//go:build windows

package fsutil

import "os"

// narrowMode does nothing on Windows, where file access is controlled by
// ACLs and os.Chmod only toggles the read-only attribute.
func narrowMode(*os.File) error {
	return nil
}

// syncDir does nothing on Windows, where a directory cannot be opened for
// syncing and MoveFileEx already commits the rename.
func syncDir(string) error {
	return nil
}
