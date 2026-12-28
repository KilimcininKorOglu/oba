// Package consensus orders commands on a group of servers with the Raft
// algorithm. A command is a sequence of bytes, so the package knows nothing
// about directories.
//
// # Structure
//
// [Core] is the algorithm. It has no clock, no network and no disk. Its owner
// feeds it messages and ticks and carries out the work that [Core.Take]
// returns. One goroutine owns a Core, so nothing in it needs a lock. The owner
// finishes the work of one Take, with its sync, before it feeds the next event.
//
// [LogFile] keeps the term, the vote and the log on the disk.
//
// # Rules in addition to basic Raft
//
//   - Pre-vote: a node asks if it could win before it starts a new term.
//   - Quorum check: a leader that hears from no majority steps down.
//   - One member changes at a time. A new member has no vote until it has the
//     data.
//
// docs/cluster-design.md describes how the server uses the package.
package consensus
