# Changelog

## [1.1.1] - 2026-12-29

**Read this before you update from 1.1.0.** This version does not open the data directory of 1.1.0, and some defaults and interfaces changed:

- **Data**: `oba backup -format ldif` of 1.1.0 does not write LDIF. While the old server runs, export the directory as `rootDN` with `ldapsearch -LLL -o ldif-wrap=no`. Then load the file into an empty data directory with `oba restore -format ldif -config <file>`. The file holds passwords in plain text, so delete it afterwards.
- **LDAP logins**: a login with a password needs LDAPS or StartTLS. `security.allowPlaintextBind: true` turns this off.
- **Access rules**: they now apply to every LDAP and REST operation. A server without rules gives access only to `rootDN`.
- **Cluster**: set up the cluster again with certificates from `oba cluster`. The settings `nodeID`, `raftAddr`, `electionTimeout`, `heartbeatTimeout` and `dataDir` are gone.
- **REST API**: `PUT /api/v1/entries/{dn}` is gone, use `PATCH`. A binary value is `{"base64": "..."}`.

### Added

- Cluster: servers connect over mutual TLS, every server takes changes, and members can be added and removed while the cluster runs. Settings, access rules and account locks are the same on all servers, and each server shows the logs of all.
- LDAP: StartTLS, password changes, Who Am I, Cancel, transactions, logins with a client certificate and SASL PLAIN.
- LDAP searches: results in pages, sorting on the server, extensible match filters, aliases and referrals.
- LDAP changes: conditions, copies of the entry before and after a change, and increments. A program can work in the name of a user when an access rule allows it.
- Directory synchronization (RFC 4533): a program that keeps a copy of the directory gets only the changes.
- Schema: the server checks every entry against the standard LDAP schema and shows the schema to clients. Own attributes can be added and removed while the server runs, from a file, the REST API or the panel.
- Links between entries: when an entry moves or is deleted, group members, managers and similar links follow.
- Passwords: stored as hashes, with a maximum age and a history that refuses old passwords.
- User IDs: the server keeps each `uid` unique and can repair duplicates.
- LDIF files for backup and restore.
- Logs: age limits for log entries and archives.
- Web panel: organization chart with photos, schema page, moving users and groups, and search and pages for users and groups. The user form has contact, work, address, photo and Linux account fields.

### Changed

- The web panel has a new design for all pages and works on phones.
- Searches use the attribute indexes, so large directories answer faster.
- Oba needs Go 1.27.5 to build. The Makefile is the only build script.
- Each release contains the license texts of third-party code in `THIRD_PARTY_LICENSES.txt`.
- The README and the guides describe the present server.

### Fixed

- Storage: committed entries survive a crash, large entries are stored in full, and a damaged backup never replaces a database.
- Security: the session token is in a cookie that scripts cannot read, locked and disabled accounts cannot log in, and failed logins of every kind count for the lockout. Nested filters and malformed messages can no longer stop the server.
- LDAP: names and values are compared by the rules of the standards, in any case and spelling. The connection limit and the timeouts take effect, and wrong requests get the correct error code.
- REST API: invalid parameters and bodies are refused with a clear error, photos and certificates stay whole, and the CSV export of logs is complete.
- Settings: each change is saved to the configuration file and takes effect at once. Invalid values are refused, and a comment after a value is read as a comment.
- Logs: no entries are lost, and each line names its source and user.
- Command line: the user commands open an encrypted database and set passwords that the server accepts.
- Web panel: a form changes only the edited values, and the session stays when the server does not answer for a moment.
