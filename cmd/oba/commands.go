// Package main provides CLI commands for the oba LDAP server.
package main

import (
	"fmt"
	"os"
)

// userCmd handles the user command.
func userCmd(args []string) int {
	if len(args) == 0 {
		return showHelp(printUserUsage)
	}

	// Check for help flags
	if args[0] == "-h" || args[0] == "--help" || args[0] == "help" {
		return showHelp(printUserUsage)
	}

	impl := newUserCmdImpl()
	subcommands := map[string]func([]string) int{
		"add":    impl.userAddCmdImpl,
		"delete": impl.userDeleteCmdImpl,
		"passwd": impl.userPasswdCmdImpl,
		"list":   impl.userListCmdImpl,
		"lock":   impl.userLockCmdImpl,
		"unlock": impl.userUnlockCmdImpl,
	}
	run, known := subcommands[args[0]]
	if !known {
		fmt.Fprintf(os.Stderr, "Unknown user subcommand: %s\n", args[0])
		fmt.Fprintln(os.Stderr, "Run 'oba user help' for usage.")
		return 1
	}
	return run(args[1:])
}

// valueOrDefault returns the value if non-empty, otherwise returns the default.
func valueOrDefault(value, defaultValue string) string {
	if value == "" {
		return defaultValue
	}
	return value
}
