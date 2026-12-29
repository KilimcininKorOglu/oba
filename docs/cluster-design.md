# Cluster Design

This document defines the replication layer of Oba. The code must follow it. `docs/cluster.md` tells an operator how to use the result.

## Promises

| #  | Promise                                                                               | Proof                                                        |
|----|---------------------------------------------------------------------------------------|--------------------------------------------------------------|
| P1 | When one of three servers stops, logins and writes continue on the other two          | Kill the leader and a follower under load                    |
| P2 | A change that got a success answer is never lost                                      | Kill, network cut and torn write, then compare               |
| P3 | A write works on every server                                                         | Send each kind of write to each server                       |
| P4 | A single server and a cluster run the same code                                       | The same backend tests run with one and three members        |
| P5 | Servers identify each other by certificate, and the traffic between them is encrypted | Connect without, with a foreign and with a wrong certificate |
| P6 | Members join and leave while the system runs                                          | Change the members under load                                |
| P7 | Server logs are separate from user data                                               | Log lines do not change the replicated log                   |

A majority of the members must run for a write. With two of three servers down, the last one still answers searches and logins, but it refuses writes.

## Structure

```
LDAP / REST / CLI
      |
   backend        checks rights, policy and schema; builds a command
      |
   replica        the only writer: forwards to the leader, waits for the result
      |
   consensus      orders the commands (Raft); knows nothing about LDAP
      |
   state machine  applies one command in one storage transaction
      |
   ObaDB
```

- A single server is a cluster with one member. It opens no cluster port and needs no certificate. No code asks "is this a cluster?" to select a write path.
- The backend gets a read-only view of the database. Only the state machine holds the engine that can write, so a write cannot go around the log.
- The consensus package carries commands as bytes. `acl`, `config`, `rest` and `logging` do not import it.

## One Source of Truth

The replicated log gives the order of all changes. The database is the result of the log up to one index, the applied index.

- The state machine stores the applied index in the same storage transaction as the change. After a crash, both are there or both are missing.
- At start, the node keeps its database and applies only the log entries after the applied index. It never clears the database.
- The log is synced to disk before a node confirms an entry. The commit of the database needs no sync of its own, because the log can repeat it. It does write the change to the file before the client gets an answer. So a backup of a running or killed server has every confirmed change. Only a failure of the whole machine can leave the file behind the log, until the next start of the server.
- The log is shortened only up to an index that the database has synced to disk.

The database holds, next to the entries, named values that no search returns: the applied index and its term, the cluster ID, the members, the replicated settings, the access rules, the key for the REST tokens, the failed logins, the results of recent requests and the list of recent changes. They change in the same transaction as the entries.

## Commands

A command is one operation: add, modify, delete, move, change settings, change access rules, record a login result, or change members.

**Before the log**, the leader does everything that depends on time, chance or configuration:

- check the rights of the user, the password policy and the schema
- hash passwords, and find the stored hash that a password delete names
- create `entryUUID` and the timestamps

**While it applies the command**, each node does the checks that depend only on the stored data:

- the entry exists, or does not exist yet
- the parent exists
- an entry to delete has no children
- each `uid` value of an entry below `ou=users` is free: no other entry there has it, as its first or as any other value, in any spelling and with any option
- the target of a move is free and is not below the entry itself

Each node gets the same answer, because these checks read no clock, no random value and no local setting. A refused command changes nothing except the applied index.

The leader holds a lock on the entries of a command from the first check until the command is applied. A move holds the lock for the whole tree. A new leader accepts writes only after it applied every entry of the leaders before it. So no change can come between the check and the result.

A move renames the entry and everything below it in one transaction. It works the same with one and with three members.

A move or a delete can change other entries that name the entry (see "Links Between Entries" in `docs/ldap-design.md`). The leader finds them and puts a modify for each one into the same command, before the move or the delete. So a delete also holds the lock for the whole tree.

**A transaction of a client** (see "Transactions" in `docs/ldap-design.md`) is one command with all its updates, so each server applies all of them or none.

- Each update must see the result of the ones before it. The leader therefore tries them first: it applies them one after the other in a transaction of the database that it always takes back. The checks of each update read through this transaction.
- The trial uses the same code that later applies the command, so both give the same answer. When an update fails, nothing goes into the log, and the answer names the update.
- The leader holds the lock for the whole tree from the start of the trial until the command is applied. The state machine applies no other command and takes no snapshot of another server during the trial, because a change that is taken back must not influence them.
- New passwords are hashed before the trial, because this takes long.
- All entries that one command writes are together at most 64 MB, the same limit as for one entry and for a moved tree.

## Writes on Every Server

1. A server that is not the leader sends the operation and the DN of the user to the leader over the cluster connection.
2. The leader checks the rights, orders the command and answers with the result and the index.
3. The first server waits until it applied that index and then answers the client. The client can read its own change on the same server at once.

Each request has an ID. The state machine stores the results of the last 10,000 requests. When the connection or the leader fails, the server sends the request again with the same ID, and a command that was already applied is not applied twice.

A client can ask for a copy of the entry from before or after its change (see "Changes with Conditions and Copies" in `docs/ldap-design.md`). The leader makes the copy with the rights of the user while it holds the lock, and puts it into the command as the reply. The state machine stores the reply with the result, so a repeated request gets the same reply, also from a new leader. The stored replies together take at most 16 MB. The oldest ones go first, and their results stay. One reply cannot be larger than that.

When no leader answers within 10 seconds, the client gets `unavailable` (LDAP 52, HTTP 503). The message says that the result is not known if the request was already sent. The server never reports such a write as failed.

### Recent Changes

Programs that keep a copy of the directory ask what changed after a position of the log (see "Copies of the Directory" in `docs/ldap-design.md`). Each server must give the same answer, so the state machine stores what it needs in the transaction of the change:

- Each entry holds the index of the command that last changed it, in the operational attribute `obaChangeIndex`. A move changes the whole tree. An entry without the attribute is older than every cookie.
- The list of changes holds, for each changed entry, the index, the `entryUUID`, and the key before and after the change. It keeps the last 10,000 changed entries. The oldest commands go first, always as a whole, and the list knows after which index it is complete. A command that alone changes more entries than that leaves an empty list.
- The origin names the data. It is the request ID of the first command that changes an entry, so no server needs a random value of its own. A restore sets a new origin, because the positions before and after it do not belong together. A modify that turns an entry with children into a referral, or back, also sets a new origin: it hides or shows entries that did not change.

A reader gets a snapshot of the database together with the position and the list that belong to it. The state machine applies no command while it opens this snapshot.

## Reads

Each server answers searches and logins from its own database. A server can be behind the leader by the time of one heartbeat.

A server reports "not ready" at `/api/v1/cluster/ready`, so that the load balancer does not use it, in these cases:

- It lost the majority for longer than the election timeout.
- It does not have the data yet: it is new, it was away, or it is behind for longer than the election timeout. Each heartbeat names the last confirmed entry of the leader, and the server compares it with what it applied.

It still answers clients that connect to it directly.

## Failed Logins

The counter of failed logins is replicated, so an attacker cannot use each server for a new set of attempts. Only accounts that exist are counted in the log. Attempts on other names are counted in the memory of the server, so that random names cannot fill the log. Without a majority, the server counts in memory.

A login never waits for the leader. The server counts at once in its memory and sends the count to the leader afterwards. The leader adds the counts of all servers and locks the account when the sum reaches the limit. To unlock an account is a change like any other, so it needs the leader.

## Consensus

Raft, with these rules in addition to the basic algorithm:

- **Pre-vote**: a node asks if it could win before it starts a new term. A node that comes back from a network cut does not disturb the leader.
- **Quorum check**: a leader that hears from no majority for one election timeout steps down. Its waiting writes get "result not known".
- **One event loop**: one goroutine owns the whole state. Messages, timers and disk results are events. No other goroutine changes the state.
- **Clock, network and disk are parameters**, so a test can run thousands of failures from one seed and repeat each one.
- **Batches**: the entries that wait together are synced together.

The term, the vote and the log are in one file format with a checksum for each record. A damaged last record is dropped, because no node confirmed it. Any other damage stops the node with an error.

Default timing: heartbeat 100 ms, election timeout 1 to 2 s.

### Snapshots

After each `snapshotInterval` entries a node syncs its database and shortens the log. The database is the snapshot, so there is no second copy on the disk. A member that is too far behind gets the content of the leader's database in parts. It replaces the content of its database in one atomic step, and only when all parts arrived.

## Members

- The members are part of the replicated state. `cluster.peers` in the configuration file counts only at the very first start.
- One change adds or removes one member. The next change starts only after the one before is complete.
- A new server starts with an empty data directory and `cluster.join: true`. It gets the data first and has no vote until it has caught up.
- A leader that removes itself first gives the leadership to another member.
- A removed server is refused by the others and answers no writes.
- A single server becomes a cluster when a second member is added. It needs `cluster.enabled` and a certificate for this.
- A server whose own `cluster.address` changed tells the cluster its new address.
- The data has an ID. A server keeps this ID in a file of its data directory and refuses servers with other data.
- The cluster records which members have the data. A member that comes back without its data lost what it confirmed, so its vote is worth nothing. The others refuse it until an administrator removes it and adds it again with an empty directory.

A server starts without a leader. The work that only a leader can do, such as the first entries of a new database, runs each time a server becomes the leader. A server that still starts takes no requests of others; they try again until it is ready.

A server whose log or database fails, for example with a full disk, ends its process. It must not stay in service with old answers.

## Certificates

Each cluster has its own certificate authority. The certificate of a server names the cluster ID and the node ID, so no setting repeats the node ID. TLS 1.3 is the only accepted version. A renewed certificate needs no restart.

A connection is accepted only when the certificate comes from the authority of the cluster, names this cluster ID, and names a node ID that is a member. A server that calls node 2 also refuses an answer from node 3.

`oba cluster init-ca` and `oba cluster issue-cert` create the files. The key of the authority is not needed on a running server. With more than one member, a server without certificates does not start. No key is stored in the repository: the Docker setup creates its certificates at the first start.

## Settings and Access Rules

The settings that can change at run time and the access rules are part of the replicated state. The files give the first values. After the first change through the API, every restart uses the stored values.

With one member, the server also writes an API change to the file and takes an edit of the file as a change, also an edit made while the server was stopped. With more members the files have no effect after the first change, because the files of the servers can differ.

To find an edit, each stored value holds a note: the ID of the server and the content of its file at the last use. When the note is of this server and the file has another content, the file was edited. When the note is of another server, the file proves nothing, so the stored value stays and the note is renewed. Settings have one note per setting, the access rules have one note for the whole list.

A change that the server could not write to its file is active and stored. The answer says that the file is behind.

## Server Logs

Each server writes its logs to its own log database, with its own limit and archive. Log lines never enter the replicated log.

The log API asks all members over the cluster connection and merges the answers by time. The answer names the members that did not reply. The logs of a stopped server are visible again when it is back.

## Commands on the Data Directory

- `oba user` writes to a stopped server only when it is the only member. In a larger cluster it refuses and names the API, because a local change would make the servers different.
- `oba restore` creates the data of a single server with a new cluster ID. It leaves a mark in the directory, and the next start drops the old log and the old members. The new log starts after the restored data, 1000 entries and terms further than the backup. So no server can build the data from the log alone, and no entry of a new server has the same index and term. The other servers then join with empty directories and get the whole data. The same holds for a restore from an LDIF file (see "LDIF Files" in `docs/ldap-design.md`).

## Tests

**Simulation** of three and five nodes with a seed: lost, late and repeated messages, network cuts, crashes before and after a sync, torn records, slow disks, member changes. After each step:

- a term has at most one leader
- no confirmed write is missing on a later leader
- nodes with the same applied index have the same content
- a request ID has at most one effect

**Real processes**: `kill -9` of the leader and of a follower under load, and a network cut between containers, then a comparison of all confirmed writes on all servers.

## Order of the Work

Each step ends with passing tests and its own commit. The old package stays in use until step 4.

1. Storage: named values in a transaction, commit without sync, sync on request
2. Consensus package with the simulation
3. State machine and commands
4. Backend and server use the new layer, and `internal/raft` is deleted
5. Certificates, forwarding between servers and member changes
6. Server logs on each node, with collection in the API and the panel
7. Docker setup, operator documentation and the tests with real processes
