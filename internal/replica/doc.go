// Package replica is the only writer of the database. A write is a Command. The
// consensus package puts the commands of all servers into one order, and the
// Machine of each server applies them to its database.
//
// A command is applied in one transaction, together with its position in the
// log. Each server decides alike if it refuses a command, because the checks
// read only the stored data. All checks that need the time, the configuration or
// the rights of a user come before the log.
package replica
