// Package fsutil creates and writes the files and directories Oba owns with
// owner-only permissions.
//
// Every data, log, configuration and backup file holds directory content,
// password hashes or secrets, so the package creates files with [FileMode]
// (0600) and directories with [DirMode] (0750). [OpenFile] also narrows the
// mode of a file that an older release created with wider permissions.
//
// [WriteFile] replaces a file atomically: it writes a temporary file in the
// same directory, syncs it, and renames it over the target, so a crash or a
// failed write never leaves a truncated target behind.
package fsutil
