// Package backup writes and reads the backups of ObaDB.
//
// # Native Backups
//
// A native backup holds the storage files of a data directory. It is the full copy of a
// database, with its settings and its schema:
//
//	stats, err := backup.NewBackupManager(nil).Backup(&backup.BackupOptions{
//	    OutputPath: "/backup/oba-20260218.bak",
//	    DataDir:    "/var/lib/oba",
//	    Compress:   true,
//	})
//
// RestoreManager writes the files back and checks them with the checksum of the backup:
//
//	stats, err := backup.NewRestoreManager("/var/lib/oba").Restore(&backup.RestoreOptions{
//	    InputPath: "/backup/oba-20260218.bak",
//	    Verify:    true,
//	})
//
// The server must be stopped for both. The next start makes the restored database the
// data of a single server.
//
// # LDIF
//
// LDIF is the text form of entries (RFC 2849). WriteLDIFFile and ReadLDIFFile work with
// names and values only and know no schema:
//
//	err := backup.ReadLDIFFile("/backup/data.ldif", backup.LDIFOptions{}, func(record backup.LDIFRecord) error {
//	    fmt.Println(record.DN)
//	    return nil
//	})
//
// The commands of cmd/oba connect them to a database. They build a restored database in
// a directory of its own, and InstallDatabase moves it to its place. See "LDIF Files" in
// docs/ldap-design.md for the rules.
//
// # Errors
//
//   - ErrInvalidBackup: the backup file is malformed
//   - ErrInvalidMagic: the file is no backup of ObaDB
//   - ErrChecksumMismatch: the content does not fit its checksum
//   - ErrInvalidLDIF: a line of an LDIF file is wrong
//   - ErrDatabaseExists: the data directory already holds a database
package backup
