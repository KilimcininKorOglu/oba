package main

import (
	"fmt"
	"io"
	"os"
)

// showHelp prints a usage text to stdout and returns the exit code.
func showHelp(print func(io.Writer) error) int {
	if err := print(os.Stdout); err != nil {
		fmt.Fprintf(os.Stderr, "Error: failed to print the help: %v\n", err)
		return 1
	}
	return 0
}

// printUsage prints the main usage information to the given writer.
func printUsage(w io.Writer) error {
	_, err := fmt.Fprint(w, `oba - Zero-dependency LDAP server

Usage:
  oba <command> [options]

Commands:
  serve       Start the LDAP server
  backup      Create database backup
  restore     Restore from backup
  user        User management
  config      Configuration management
  cluster     Certificates of a cluster
  reload      Reload the access rules without a restart
  version     Show version information

Use "oba <command> -h" for more information about a command.
`)
	return err
}

// printServeUsage prints the serve command usage.
func printServeUsage(w io.Writer) error {
	_, err := fmt.Fprint(w, `Start the LDAP server

Usage:
  oba serve [options]

Options:
  -config string
        Path to configuration file
  -address string
        Listen address (overrides config, default ":389")
  -tls-address string
        TLS listen address (overrides config, default ":636")
  -data-dir string
        Data directory path (overrides config, default "/var/lib/oba")
  -log-level string
        Log level: debug, info, warn, error (overrides config)
  -h, -help
        Show this help message

Environment Variables:
  OBA_SERVER_ADDRESS       Override server listen address
  OBA_SERVER_TLS_ADDRESS   Override TLS listen address
  OBA_STORAGE_DATA_DIR     Override data directory path
  OBA_LOGGING_LEVEL        Override log level
  OBA_SECURITY_ALLOW_PLAINTEXT_BIND
                           Accept passwords on LDAP connections without TLS
  OBA_CLUSTER_ENABLED, OBA_CLUSTER_LISTEN, OBA_CLUSTER_ADDRESS,
  OBA_CLUSTER_CA_CERT, OBA_CLUSTER_CERT, OBA_CLUSTER_KEY,
  OBA_CLUSTER_JOIN, OBA_CLUSTER_PEERS, OBA_CLUSTER_SNAPSHOT_INTERVAL
                           Override the cluster settings
`)
	return err
}

// printClusterUsage prints the cluster command usage.
func printClusterUsage(w io.Writer) error {
	_, err := fmt.Fprint(w, `Certificates of a cluster

Usage:
  oba cluster <subcommand> [options]

Subcommands:
  init-ca     Create the certificate authority of a new cluster
  issue-cert  Create or renew the certificate of a server

Keep ca.key away from the servers. Only issue-cert needs it.

Use "oba cluster <subcommand> -h" for more information.
`)
	return err
}

// printBackupUsage prints the backup command usage.
func printBackupUsage(w io.Writer) error {
	_, err := fmt.Fprint(w, `Create database backup

Usage:
  oba backup [options]

Options:
  -output string
        Output file path (timestamp added automatically)
  -data-dir string
        Data directory path (required without -config)
  -config string
        Configuration file of the server, with the data directory and the
        encryption key that an LDIF export needs
  -compress
        Compress backup file
  -incremental
        Create incremental backup
  -format string
        Backup format: native, ldif (default "native")
  -base-dn string
        Top entry of an LDIF export (default all entries)
  -user-attributes
        LDIF without the attributes that only a server sets, for ldapadd
  -no-timestamp
        Don't add timestamp to filename
  -h, -help
        Show this help message

Examples:
  oba backup --data-dir /var/lib/oba --output /backup/oba.bak
  # Creates: /backup/oba-20260220-131025.bak

  oba backup --data-dir /var/lib/oba --output /backup/oba.bak --no-timestamp
  # Creates: /backup/oba.bak
`)
	return err
}

// printRestoreUsage prints the restore command usage.
func printRestoreUsage(w io.Writer) error {
	_, err := fmt.Fprint(w, `Restore from backup

Usage:
  oba restore [options]

Options:
  -input string
        Input backup file path (required)
  -data-dir string
        Target data directory path (required without -config)
  -config string
        Configuration file of the server, with the data directory, the base DN,
        the schema file and the encryption key that an LDIF restore needs
  -verify
        Verify checksums before restore (native)
  -format string
        Backup format: native, ldif (default "native"). An LDIF restore needs a
        data directory without a database
  -file-urls
        Read the files that values of the LDIF file name. Use it only for a file
        that you trust
  -h, -help
        Show this help message
`)
	return err
}

// printUserUsage prints the user command usage.
func printUserUsage(w io.Writer) error {
	_, err := fmt.Fprint(w, `User management

Usage:
  oba user <subcommand> [options]

Subcommands:
  add         Add a new user
  delete      Delete a user
  passwd      Change user password
  list        List users
  lock        Lock a user account
  unlock      Unlock a user account

The server must be stopped. An encrypted database needs -config.

Use "oba user <subcommand> -h" for more information.
`)
	return err
}

// printConfigUsage prints the config command usage.
func printConfigUsage(w io.Writer) error {
	_, err := fmt.Fprint(w, `Configuration management

Usage:
  oba config <subcommand> [options]

Subcommands:
  validate    Validate configuration file
  init        Generate default configuration
  show        Show effective configuration

Use "oba config <subcommand> -h" for more information.
`)
	return err
}

// printVersionUsage prints the version command usage.
func printVersionUsage(w io.Writer) error {
	_, err := fmt.Fprint(w, `Show version information

Usage:
  oba version [options]

Options:
  -short
        Show only version number
  -h, -help
        Show this help message
`)
	return err
}
