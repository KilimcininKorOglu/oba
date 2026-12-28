// Package main provides the reload command for the oba LDAP server.
package main

import (
	"flag"
	"fmt"
	"io"
	"os"
	"strconv"
	"strings"
	"syscall"
)

// reloadCmd handles the reload command.
func reloadCmd(args []string) int {
	fs := flag.NewFlagSet("reload", flag.ContinueOnError)
	fs.SetOutput(os.Stderr)

	pidFile := fs.String("pid-file", "/var/run/oba.pid", "Path to PID file")
	help := fs.Bool("h", false, "Show help message")
	helpLong := fs.Bool("help", false, "Show help message")

	if err := fs.Parse(args); err != nil {
		return 1
	}

	if *help || *helpLong {
		return showHelp(printReloadUsage)
	}

	// Get component to reload
	remaining := fs.Args()
	if len(remaining) < 1 {
		fmt.Fprintln(os.Stderr, "Error: component name required")
		fmt.Fprintln(os.Stderr, "Usage: oba reload <component>")
		fmt.Fprintln(os.Stderr, "Components: acl")
		return 1
	}

	component := remaining[0]

	switch component {
	case "acl":
		return reloadACL(*pidFile)
	default:
		fmt.Fprintf(os.Stderr, "Error: unknown component: %s\n", component)
		fmt.Fprintln(os.Stderr, "Supported components: acl")
		return 1
	}
}

// reloadACL sends SIGHUP to the oba process to reload ACL.
func reloadACL(pidFile string) int {
	// Check environment variable override
	if envPid := os.Getenv("OBA_PID_FILE"); envPid != "" {
		pidFile = envPid
	}

	// The path comes from the flag or environment of the user who runs the
	// command, so it reaches no file that user cannot read already.
	data, err := os.ReadFile(pidFile) // #nosec G304 G703
	if err != nil {
		if os.IsNotExist(err) {
			fmt.Fprintf(os.Stderr, "Error: PID file not found: %s\n", pidFile)
			fmt.Fprintln(os.Stderr, "Is the oba server running?")
		} else {
			fmt.Fprintf(os.Stderr, "Error: failed to read PID file: %v\n", err)
		}
		return 1
	}

	// Parse PID
	pidStr := strings.TrimRight(string(data), "\r\n ")

	// Zero and negative numbers name groups of processes and no server.
	pid, err := strconv.Atoi(pidStr)
	if err != nil || pid <= 0 {
		fmt.Fprintf(os.Stderr, "Error: invalid PID in %s: %s\n", pidFile, pidStr)
		return 1
	}

	// Find process
	process, err := os.FindProcess(pid)
	if err != nil {
		fmt.Fprintf(os.Stderr, "Error: failed to find process %d: %v\n", pid, err)
		return 1
	}

	// Send SIGHUP
	if err := process.Signal(syscall.SIGHUP); err != nil {
		fmt.Fprintf(os.Stderr, "Error: failed to send SIGHUP to process %d: %v\n", pid, err)
		return 1
	}

	fmt.Printf("Sent SIGHUP to oba process (PID %d)\n", pid)
	fmt.Println("Check server logs for reload status")
	return 0
}

// printReloadUsage prints the reload command usage.
func printReloadUsage(w io.Writer) error {
	_, err := fmt.Fprint(w, `Usage: oba reload <component> [options]

Reload server configuration without restart.

Components:
  acl         Reload ACL configuration from file

Options:
  -pid-file   Path to PID file (default: /var/run/oba.pid)
  -h, -help   Show this help message

Environment Variables:
  OBA_PID_FILE  Override PID file path

Examples:
  oba reload acl
  oba reload acl -pid-file /tmp/oba.pid
`)
	return err
}
