// Package main provides the entry point for the oba LDAP server CLI.
package main

import (
	"fmt"
	"os"
)

func main() {
	exitCode := run(os.Args)
	os.Exit(exitCode)
}

// run executes the CLI and returns an exit code.
// This is separated from main() to facilitate testing.
func run(args []string) int {
	if len(args) < 2 {
		showHelp(printUsage)
		return 1
	}

	help := func([]string) int { return showHelp(printUsage) }
	command, known := map[string]func([]string) int{
		"serve":   serveCmd,
		"backup":  backupCmd,
		"restore": restoreCmd,
		"user":    userCmd,
		"config":  configCmd,
		"cluster": clusterCmd,
		"reload":  reloadCmd,
		"version": versionCmd,
		"help":    help,
		"-h":      help,
		"--help":  help,
	}[args[1]]
	if !known {
		fmt.Fprintf(os.Stderr, "Unknown command: %s\n", args[1])
		fmt.Fprintln(os.Stderr, "Run 'oba help' for usage.")
		return 1
	}
	return command(args[2:])
}
