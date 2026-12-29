# LDAP Design

This document defines two parts of the LDAP server: the life of a connection, and the schema with the names and values that depend on it. The code must follow it. Change this document first when the design changes. `docs/cluster-design.md` defines how a change reaches the database.

## Connections

### Structure

Each connection has two goroutines:

- The **reader** reads messages, checks their form and puts each request into a queue. It handles `Abandon`, `Cancel` and `Unbind` itself, at once.
- The **worker** takes the requests from the queue and runs them one at a time, in the order in which they arrived. So a client that sends a write and then a search finds its own change.

A persistent search leaves the worker and runs beside it until it ends. One lock protects the output, so messages of different operations never mix.

The queue holds at most 64 requests, and together they are not larger than one message of the largest allowed size. When it is full, the reader waits. A client can thus never make the server hold an unlimited amount of data.

### Operations

The connection keeps each operation from its arrival to its last response, under its message ID. An operation is waiting, running or finished, and it has a context that ends when the operation is stopped.

| Event                               | Waiting request           | Running search          | Persistent search       | Running write |
|-------------------------------------|---------------------------|-------------------------|-------------------------|---------------|
| `Abandon` of this operation         | dropped, no response      | stops, no more messages | stops, no more messages | continues     |
| `Cancel` of this operation          | `canceled`                | stops, `canceled`       | stops, `canceled`       | `tooLate`     |
| `Bind` arrives                      | runs before the bind      | stops, no more messages | stops, no more messages | completes     |
| `Unbind`, or the connection is lost | runs, a search is dropped | stops                   | stops                   | completes     |
| The server stops                    | dropped                   | stops                   | stops                   | completes     |

- Every running operation that is not a search counts as a running write in this table. A compare or an extended operation is short, so stopping it gains nothing.
- After `Unbind` or a lost connection, the waiting binds and changes run in their order, each with the rights of its own user. They send no response.
- `Bind` waits until every search has ended before it changes the user, so no search goes on with the rights of the new user.
- `Abandon`, `Bind`, `Unbind`, `StartTLS` and `Cancel` cannot be abandoned or canceled (RFC 4511, 4.11; RFC 3909, 3). `Cancel` answers `cannotCancel` for them and `noSuchOperation` for an unknown ID.
- A request with the message ID 0, or with the ID of an operation that is not finished, is a protocol error (RFC 4511, 4.1.1.1).
- `StartTLS` gets `operationsError` when another operation is not finished (RFC 4513, 3.1.1). The reader reads nothing after `StartTLS` until the handshake is over, so no plain text enters the protected session.
- The rights of an operation are those of the user at the time when it starts.

### End of a Connection

When the server ends a connection on its own, it sends a Notice of Disconnection (RFC 4511, 4.4.1) with the reason:

| Reason                                        | Result code            |
|-----------------------------------------------|------------------------|
| A message has a wrong form or an unknown type | `protocolError`        |
| The account of the user was closed            | `strongerAuthRequired` |
| The server stops                              | `unavailable`          |
| The server has too many connections           | `busy`                 |

An LDAPS client above the limit gets no notice, because the server does not start a handshake for it.

At a stop, the server closes the listeners, tells each connection to end and waits only for running writes. An idle client does not delay the stop. A client that takes no data delays it by at most 5 seconds. An open TLS handshake is ended.

### Limits

| Setting                 | Meaning                                                                                                 |
|-------------------------|---------------------------------------------------------------------------------------------------------|
| `server.maxConnections` | Open LDAP and LDAPS connections together. A new connection above the limit is closed. 0 means no limit. |
| `server.readTimeout`    | Longest time from the first byte of a message to its last, and for a TLS handshake. 0 means no limit.   |
| `server.writeTimeout`   | Longest time for the client to take one message. 0 means no limit.                                      |

A connection without a request stays open, because connection pools and persistent searches depend on it. A changed setting holds for the next message or the next connection. No open connection is closed because of a lower limit.

### Passwords Without Encryption

The server refuses a bind with a password on a connection without TLS with `confidentialityRequired`, before it looks at the password (RFC 4513, 2 and 6.3.3). `security.allowPlaintextBind: true` turns this off. The Docker files for tests set it, because they have no certificate for LDAP.

### Age and History of Passwords

The entry holds the state of its password in two attributes of draft-behera-ldap-password-policy-11 (5.3.2 and 5.3.5). Only the server sets them.

| Attribute        | Content                                                                 |
|------------------|-------------------------------------------------------------------------|
| `pwdChangedTime` | Time of the last change of the password                                 |
| `pwdHistory`     | Hashes of the passwords before, oldest first, with the time of each end |

- **Writing**: the leader compares `userPassword` before and after each change, so every way to change a password has the same effect. It always sets `pwdChangedTime`, also without a policy, so a later `maxAge` works for passwords from before. It keeps `historyCount` old hashes and drops the others at the next change of the password.
- **Secret**: `pwdHistory` is protected like `userPassword`. No search, filter, compare, copy or stream shows or tests it, not even for the administrator.
- **Reuse**: with a `historyCount` above 0, the present password and the `historyCount` passwords before it are refused with `constraintViolation`. The check comes last, so the answer to a wrong old password tells nothing about the new one. `rootDN` is exempt, as from the other rules of the policy.
- **Work outside the lock**: a comparison with a hash is slow on purpose. The leader makes the comparisons before it locks the entry. In the lock it repeats only those with hashes that it has not seen.
- **Expiry**: a login with a password that is older than `maxAge` gets `invalidCredentials` with the message `the password has expired`. The server says this only after the right password, and it does not count as a failed login. A compare with an expired password is false. A login with a certificate or a REST token uses no password, so it has no expiry. `rootDN` has its password in the configuration, so it does not expire. An entry without `pwdChangedTime` does not expire.
- **New password after the expiry**: the Password Modify operation (RFC 3062) also works on a TLS connection without a login, when the request names the user and holds the old password. The server checks that password like a login, with the lock and the count of failed logins, and all wrong requests get the same answer. The change then has the rights of the named user. This is no way around a closed account.

### SASL

The bind handler decides which user is logged in. The name in a SASL bind request has no effect (RFC 4513, 5.2.1.2). The server supports two mechanisms and shows in `supportedSASLMechanisms` only those that the present connection can use:

| Mechanism                | Needs                                           | Without it                    |
|--------------------------|-------------------------------------------------|-------------------------------|
| `EXTERNAL` (RFC 4422, A) | TLS and a certificate that the client CA signed | `inappropriateAuthentication` |
| `PLAIN` (RFC 4616)       | TLS, also with `security.allowPlaintextBind`    | `confidentialityRequired`     |

`server.tlsClientCA` names the file with the client CA. With it, the server asks each LDAP client for a certificate. A client without one can still connect and log in with a password. A certificate that the CA did not sign, or that has expired, ends the handshake. The REST API does not ask for a certificate.

- `EXTERNAL`: the subject of the certificate, from its last part to its first, is the DN of the user. An entry with this DN must exist, and no administrator may have closed it. The root account of the configuration has no entry, so it cannot log in this way. Failed logins with a password do not lock this way in, and a login with a certificate does not reset their count.
- `PLAIN`: the authentication identity is the DN of the user, with or without `dn:` before it. The login then follows the same path as a simple bind, with the same lock and the same count of failed logins. The password is compared as it is, without SASLprep, as in a simple bind. A request without credentials gets an empty challenge with `saslBindInProgress`.
- An authorization identity must name the user who logs in, as `dn:` and the DN in any spelling. Every other one is refused. An empty identity is never an anonymous login.
- A refused login gives `invalidCredentials`.

### Work in the Name of Another User

A program that is logged in with its own account can ask the server to run a single request with the rights of another user (RFC 4370). The control holds the identity: `dn:` and the DN of an account, or nothing for an anonymous user.

- An access rule must give the right `proxy` to the program, on the entry of the other user. `all` does not include this right, and the default policy never gives it. The root account of the configuration needs no rule.
- An anonymous client has no other identity. Nobody but the root account itself can work as the root account. An account that is missing, or that an administrator has closed, cannot be used. Each of these cases gives the same answer, `authorizationDenied`. Every logged-in user can work as an anonymous one.
- The operation then has exactly the rights of the other user, and none of the program. A change names the other user as its author.
- The server checks the right for each request, for each event of a persistent search, and at the end of a transaction. Each page of a paged search needs the same user.
- The control fits search, compare, add, delete, modify, rename, Password Modify, Who am I and Start Transaction. A transaction belongs to the user of its start, so the control on its updates or on its end gives `protocolError`. The refused end leaves the transaction open.
- A control that is not critical, or a second one, gives `protocolError` on every operation.
- The log names both users: `login` is the program and `other_user` is the other one. A refused request has only the `identity` that the program sent.

### Root DSE

A search with an empty base and the scope `base` reads the root DSE (RFC 4512, 5.1). Every client can read it, also before a login and without a rule.

- The filter and the attribute list work as for each other entry. All attributes but `objectClass` are operational, so a client gets them only by name or with `+` (RFC 3673).
- `supportedControl`, `supportedExtension` and `supportedFeatures` name only what the server does. A new control, operation or feature is added there together with its code.
- A search below the root does not find the root DSE. The scope `one` holds only entries with a name of one part, such as `o=company`. A client finds the top entries of the server in `namingContexts`.

### Aliases

An entry of the class `alias` is another name for the entry in its `aliasedObjectName` (RFC 4512, 2.6). Only a search follows it, and only as `derefAliases` asks (RFC 4511, 4.5.1.3). Every other operation, REST included, works on the alias itself.

- For the base (`derefFindingBaseObj`, `derefAlways`), the server replaces the part of the name that is an alias. So with `cn=staff` as an alias for `ou=users`, the base `uid=alice,cn=staff` is `uid=alice,ou=users`. This repeats until no alias is left.
- Below the base (`derefInSearching`, `derefAlways`), the target of each alias in the scope becomes a place of the search, and the alias itself is no result. For the scope `one` this is only the target, for `sub` everything below it too. The filter does not have to match the alias. A place inside another place is searched once, so each entry comes once.
- The user must be able to find the alias and read its `aliasedObjectName`. An alias that the user may not find is the same as a missing entry. The access rules of each found entry apply as always.
- For the base, a target that is missing or hidden gives `aliasProblem`, an alias that the user may not follow gives `aliasDereferencingProblem`, and more than 32 steps give `loopDetect`. Below the base, such an alias is left out.
- An alias has no entries below it. The rule belongs to the ordered write, so an add or a move below an alias gives `aliasProblem` on each server.
- A persistent search follows the base. It reports no changes at the targets of aliases below the base, because they are outside of its scope.

### Referrals

An entry of the class `referral` tells that another server holds the subtree with its name (RFC 3296). Its `ref` values are the URIs of that subtree. An LDAP client gets the URIs instead of the entry, and nothing at or below it.

- An operation on a name at or below such an entry gives `referral` with the URIs. In a search, each such entry in the scope gives one `SearchResultReference`, whether the filter matches or not. The target of an alias can give one too.
- The DN in a URI is the DN in `ref`, plus the part of the wanted name that is below the referral entry. The attributes, scope and filter of `ref` are left out, and its extensions stay. A URI for a search names the scope: that of the request for the base, and for a reference `sub`, or `base` in a search of one level. A URI of another scheme stays as it is.
- With the control `ManageDsaIT`, the server treats these entries as normal ones. REST always does, because it manages the entries of this server. Entries below a referral are possible only this way.
- The user must be able to find the entry and read its `ref`. For any other user the subtree is missing: a search leaves it out, and an operation gives `noSuchObject`, or `insufficientAccessRights` without the right to do it.
- A move to a name at or below a referral, and a move of a tree with a referral in it, gives `affectsMultipleDSAs`.
- A bind with a name at or below a referral gives `invalidCredentials`.
- The server that gets the request answers with a referral, and the leader checks again before a change. A write refuses a `ref` value that holds no URI or a wrong LDAP URL. The server does not check whether the other server exists.
- References do not count for the size limit. In a paged search they come with the first page. A persistent search sends them with its first results, and reports no changes at or below a referral. It does report that the referral entry itself was deleted.

### Links Between Entries

Some attributes name another entry, such as `member` a user and `manager` another user. When this entry moves or goes, the server changes the links to it in the same command. So no group keeps the name of an entry that is no longer there.

- The attributes are `member`, `uniqueMember`, `manager`, `owner`, `roleOccupant`, `secretary` and `seeAlso`, also with options.
- **Move**: each link to the entry or to an entry below it gets the new name. A link that then stands in the attribute twice stays once. A move that changes only the spelling leaves the links as they are, because they are equal.
- **Delete**: the links to the entry are removed. When an entry would not be valid without its link, such as a group without its only member, the delete gives `unwillingToPerform` and changes nothing. The message names those entries that the user may find.
- The user needs only the rights for the move or the delete itself, not for the entries with the links. These entries get a new `modifyTimestamp`, and `modifiersName` is the user.
- In a transaction each update sees the links as the update before it left them. So a client can delete a group and its only member together, the group first.
- All changed entries belong to the command, so they count for its size limit.
- These names do not follow: `creatorsName` and `modifiersName`, because they tell what happened, the target of an alias, a `uniqueMember` with a bit string after the name, own attributes, and the access rules.
- An add or a modify can still name an entry that does not exist (RFC 4519 asks for no check).

### Paged Results

A client can read the result of a search in pages (RFC 2696). The first page fixes the list of entries. The server keeps only their names, and reads the entries for each page.

- The open search belongs to the connection. Its cookie is worth nothing on another connection, and so also nothing on another server of a cluster. A bind ends all paged searches of the connection.
- A cookie is random and good for one request. The request must be the same as the first one, except for the page size. Any other cookie or request gets `unwillingToPerform`, and a search whose cookie came with another request ends.
- A connection has at most 8 open paged searches. One more ends the oldest.
- Each page follows the access rules and the account state of its own time. An entry that was deleted, or that does not match any more, is left out. A new entry does not appear.
- The size limit of the request holds for all pages together. The page that reaches it ends the search with `sizeLimitExceeded`. A page size that is not below the size limit has no effect. The time limit holds for each page.
- The size in the response is the number of entries that the user could find at the start. It never counts entries that the access rules hide.
- The page size 0 with a cookie ends the search. The page size 0 without a cookie asks for all entries at once.
- A persistent search has no pages. It ignores the control, and refuses it when it is critical.

### Sorted Results

A client can ask for a sorted result (RFC 2891).

- An attribute is sorted by its own ordering rule. Most attributes of the RFCs have none, such as `cn`, `sn`, `uid` and `mail`. The server then answers `inappropriateMatching`, unless the client names a rule, for example `sn:caseIgnoreOrderingMatch`. OpenLDAP does the same.
- A rule of the client must fit the syntax of the attribute. The two text rules, `caseIgnoreOrderingMatch` and `caseExactOrderingMatch`, fit each text syntax.
- Text is ordered by code point (RFC 4517, 4.2.12), so `Çelik` comes after `Zorlu`.
- The order follows only values that the user may read. An attribute that the access rules hide counts as missing, so the order does not tell its value.
- A missing value comes last, and first in reverse order. The least of many values decides.
- The server sorts the whole result before it applies the size limit and makes pages. The sort keys belong to the request of a paged search, so they must stay the same.
- When the server cannot sort, a critical control refuses the search with `unavailableCriticalExtension`. Any other one gives an unsorted result. The response control names the reason and the first key with an error.
- A request can have at most 8 keys. More give `unwillingToPerform`.
- A persistent search has no order. It ignores the control, and refuses it when it is critical.

### Changes with Conditions and Copies

A client can tie a change to a condition and read the entry in the same step. The leader does all of it under the lock of the entry, so no other change comes in between.

- **Assertion** (RFC 4528): the operation runs only when the filter in the control is true for its entry. Otherwise it gives `assertionFailed`. An add checks the new entry, a rename the entry under its old name. A search checks its base before it looks for entries, and a paged search does so once, for the first page. An assertion on a missing entry gives `noSuchObject`.
- The filter sees only what the user may search, as in a search. For a user who may not find the entry, no assertion is true.
- **Pre-read and post-read** (RFC 4527): the response to a successful change holds a copy of the entry from before or after it. The copy holds only attributes that the user may read, and never a password. When the user may not find the entry, the copy holds its name and no attribute. The copies of one change together take at most 16 MB. A larger one gives `adminLimitExceeded`, and nothing changes.
- **Increment** (RFC 4525): a modify can add a number to each value of an attribute with the INTEGER syntax. The number can be negative, and the size of the values has no limit. An attribute with another syntax gives `constraintViolation`, and a missing one `noSuchAttribute`.
- **Attributes of a class** (RFC 4529): `@person` in an attribute list stands for all attributes that the class `person` and its superiors require or allow. An unknown class selects nothing.

### Transactions

A client can group updates so that all of them take effect or none (RFC 5805). Start Transaction gives an identifier. Each update names it in a control and gets `success` at once, but the server only stores the update. End Transaction makes all updates in their order, or drops them.

- Add, delete, modify, rename and Password Modify can be part of a transaction. An update sees the result of the updates before it. No other client sees a part of the transaction.
- The rights, the assertion, the schema and all other rules are checked at the end. When an update fails, nothing changes, and the response holds the result code and the message ID of the update. The copies of a pre-read or post-read come with the response to End Transaction.
- A connection has at most one open transaction. A second start gives `busy`. The transaction belongs to the connection, and it locks nothing until its end.
- A transaction holds at most 1000 updates and 16 MB of requests. One more gives `adminLimitExceeded`.
- When the server refuses to store an update, it also ends the transaction and sends the Aborted Transaction Notice. Otherwise a client that sends all requests at once would store the rest of an incomplete transaction. This happens at a limit, for an update that cannot be read, for a message ID that the transaction already has, and for a control that is wrong or not critical.
- A bind, an unbind and the end of the connection drop the transaction without a notice. StartTLS gives `operationsError` while a transaction is open, so no update from before the encryption can be part of it.
- An identifier that is not open, also one of another connection, gives `unwillingToPerform`.
- Password Modify needs a new password in the request, because the response to End Transaction has no place for a generated one.

### Copies of the Directory

A program can keep a copy of a part of the directory and ask only for what changed (Content Synchronization, RFC 4533). With `refreshOnly` it asks from time to time. With `refreshAndPersist` the search stays open and the server sends each change at once. The base, the scope and the filter of the search select the content.

- **Cookie**: each answer ends with a cookie. It holds the origin of the data, the position in the replicated log, and a hash of everything that decides about the content: the user, the search without its limits, the access rules and the schema. The cookie is good on every server of the cluster. It is no secret and gives no right, because the server checks the rights at each request.
- **What changed**: the server reads the list of recent changes (see "Recent Changes" in `docs/cluster-design.md`). It sends each changed entry that is in the content, and the `entryUUID` of each one that is not. An entry can leave the content because it was deleted or moved, or because the filter does not match any more.
- **Away for too long**: when the list does not reach back to the cookie, the server looks through the content. It sends the entries that changed after the cookie, and only the `entryUUID` of all others. The client removes what the server did not name. It never gets the whole content again for this reason.
- **Another content**: when the hash or the origin is different, or the cookie cannot be read, the position means nothing. The client gets the whole content if it set `reloadHint`, and else `e-syncRefreshRequired` (4096) without a cookie. This happens after a change of the access rules or the schema and after a restore.
- **Position ahead**: a server that is behind the cookie waits until it has applied that position. After the time limit of the search, or 10 seconds, it answers `busy`. It never says that nothing changed.
- **Rights**: the client gets only entries and attributes that a search would show. The `entryUUID` of a removed entry comes only when the user may find its old name, and always without the name. It can name an entry that never matched the filter. The client ignores an `entryUUID` that it does not know.
- **Open search**: the server waits for changes, then sends the difference to the last cookie. Many changes of one entry thus become one message, and a slow client loses nothing. When the client falls behind the list of changes, or the access rules or the schema change, the search ends with `e-syncRefreshRequired`. The state is `add` for an entry that is new in the content and `modify` for one that was there.
- A base that is deleted or renamed ends the search with `noSuchObject`. Like a persistent search, the open search checks the account and the right to work in the name of another user before each answer.
- Referral entries give references with their `entryUUID`, or are normal entries with `ManageDsaIT`. An alias counts only for the base. The two other values of `derefAliases` give `protocolError`.
- The size limit and the time limit hold until the first answer is complete. The open search after it has no limit.
- The content cannot come in pages, sorted, or together with a persistent search. The server ignores such a control, and refuses it when it is critical. The schema and the root DSE have no `entryUUID` and cannot be the base.

### LDIF Files

`oba backup --format ldif` writes the entries as text, and `oba restore --format ldif` makes a database from such a file (RFC 2849).

- **Two forms**: the export has all stored attributes, also those that only a server sets, so the restore gives the same entries. `obaChangeIndex` is left out, because it means nothing in other data. With `--user-attributes` the file has no operational attribute, so a client can add its entries to another server.
- **Export**: it opens the database only for reading. The first line is `version: 1`, each entry comes after its parent, and the names have the spelling of the schema. A value that is no `SAFE-STRING` is in base64.
- **Reading**: a line that the reader does not understand stops it with the number of the line. A file without a version line is accepted, and so is a value in UTF-8 without base64, because many programs write such files.
- **Changes**: a record with `changetype` or `control` is refused. A change needs a running server, so `ldapmodify` is the program for such a file, also for the `increment` of RFC 4525.
- **Values in other files**: a value such as `jpegPhoto:< file:///photo.jpg` is refused. A file from somebody else could name a file with secrets, which would then be readable in the directory. The operator can allow it with `--file-urls`, for file URLs with a full path.
- **Restore**: the entries go through the schema check and the replicated log of a single server, like new ones. They keep `entryUUID`, the times, the names of their authors and the age and history of their passwords. The password policy does not check the passwords of a backup. What is missing gets a new value, and what the server finds itself, such as `structuralObjectClass`, is not taken from the file. Two entries with one `entryUUID` are refused. A password in plain text is stored as a hash.
- **All or nothing**: the restore builds the database in a directory of its own and moves it to its place at the end. It refuses a data directory that already holds a database.
- **Own schema**: the full form starts with the entry `cn=subschema`, which holds only the own definitions. The restore adds them before the entries, so a field that was added while the server ran comes back. It also reads `directory.schemaFile`. With `--user-attributes` the file has no definitions, because the other server needs them in its own form.
- The file does not hold the settings, the access rules and the failed logins.

## Schema

### Definitions

The schema has two parts:

- **Standard definitions** are in the program. They come from the RFCs, plus the attributes of Oba itself, such as `obaDisabled`. Attributes that only the server uses are operational, so they need no object class.
- **Own definitions** come from the operator: through the REST API and the panel, or in a file in the LDIF form of RFC 4512, 4.2 (`directory.schemaFile`). The leader checks them and stores them in the replicated database as a named value, so all servers have the same schema.

The standard definitions come from RFC 4512, 4517, 4519, 4523, 4524, 4530, 5020, 2079, 2307, 2798, 3045, 3296 and 3672. `authPassword` of RFC 3112 is not defined: passwords have one attribute, `userPassword`, and a second one would hold hashes that the login does not use.

An own definition can add attribute types and object classes. It cannot change a standard definition or a stored own definition, because stored entries depend on it. There is one exception: an own class can get more attributes in `MAY`. This breaks no entry. When a class comes again and only its `MAY` differs, the stored class gets the attributes of both, so the order of the files and requests does not count. A wrong definition is refused as a whole, with the reason, and the old schema stays.

The schema is always enforced. No setting turns it off.

The own definitions follow these rules:

- The file holds only `attributeTypes` and `objectClasses`. Another attribute, except the `dn`, `cn` and `objectClass` of the entry, is an error. So is an unknown word in a definition.
- Every name and OID is new. Each `SUP`, `MUST`, `MAY`, `SYNTAX` and matching rule that a definition names must exist, in the standard definitions, the stored ones or the same file. No type or class is its own superior.
- A type has a `SYNTAX` or a `SUP`. The kinds of classes inherit only as RFC 4512, 2.4 allows.
- An own type cannot be operational, collective or `NO-USER-MODIFICATION`, because the server would have to maintain it.

Each server reads its file at the start and again when the file changes. A file that is missing or has a wrong form stops the start. While the server runs, such a file is only an error in the log. Then the server sends the definitions to the leader, which adds the new ones to the stored ones. A definition that is already stored with the same content changes nothing, so the files of the servers can be equal or different. When a definition differs from a stored one or names something unknown, the leader refuses the file, and the server that sent it logs the error and runs with the stored schema. Only the leader can decide this, because a file can use the definitions of another server.

The database engine is the only owner of the present schema. It builds the schema from the stored value:

- at the start, after it has read the log and before it opens or rebuilds an index
- when a change of the value is applied, in the same step, so that the next entry in the log already sees it
- when a server takes the whole content from another one, before the first entry goes into an index

All other parts ask the engine for the schema at each operation and keep no copy.

A new definition changes no comparison form. A value that names an attribute type or an object class is accepted only when the schema knows the name, so an accepted value has its form from the start. The indexes thus stay valid when a definition is added.

#### Fields

The administrator adds a field with a name, a type (text, number, date or yes/no), one or many values, and an object class. No restart is needed. The server that gets the request writes the definitions:

- The type gets the syntax and the rules for equality and order, and a text also those for substrings.
- The class is an own one, which gets the field in `MAY`, or a new auxiliary class. An entry can only have the field when it has the class.
- The OID is `2.25.` and a random UUID as a number (ITU-T X.667). It needs no registration, and a name that comes back later gets another OID.

#### Removing a Definition

The administrator can remove an own definition that nothing uses. A standard one always stays.

- The leader counts the entries that would not be valid without the definition: they have the attribute, also with options, or the class, or a value names it, such as a DN in `member`. No entry changes between the count and the removal. When there is one, the leader refuses and tells the number.
- A removed attribute type also leaves the lists of the own classes. A type or class that inherits from the definition stops the removal.
- An access rule can still name the attribute. It has no effect until the schema has the name again, as for each unknown name.
- The removal leaves the schema files alone. A file that still has the definition brings it back when its server starts or when the file changes.
- An accepted value keeps its form, because no value names the removed definition. So the indexes stay valid here too.

### Attribute Names

A type has one canonical name: the first `NAME` of its definition. The server resolves every name that comes from outside, in any case, as another name or as the OID, at the edge of the backend. After that, all code sees only the canonical name. This holds for add, modify, compare, filters, requested attributes, the names in a DN and the attribute lists of access rules.

- The database stores the canonical name in lowercase, with the options in lowercase and in alphabetical order.
- LDAP and REST return the spelling of the definition, such as `givenName` and `objectClass`.
- The server knows the options `lang-…` (RFC 3866) and `x-…`. A name with another option is an unknown name.
- A write names one attribute exactly: deleting `cn` leaves `cn;lang-tr`. Two names of one attribute in a request are the same attribute, so a value may not come twice.
- A filter, a compare and the requested attributes also find subtypes: `name` finds `cn` and `sn`, and `cn` finds `cn;lang-tr` (RFC 4512, 2.5). There, a language range such as `cn;lang-en-` finds every matching tag. Nothing can be stored under a range (RFC 3866, 3).
- An unknown name is an error in a write and in a compare (`undefinedAttributeType`). In a filter it makes the item undefined, and in the requested attributes it is ignored.
- An access rule can use any name of a type. It covers the attribute with all its options, but not the subtypes, so a rule for `name` does not cover `cn`.
- Attributes with a certificate syntax are always returned with `;binary` (RFC 4523, 2). `binary` is not part of the name: `userCertificate` and `userCertificate;binary` are the same attribute (RFC 4522). For other syntaxes, `binary` is an unknown option.
- An index holds the values of one type with all its options. It does not answer for a type that has subtypes; the search then reads the scope.

### Values

Each equality rule has one function that turns a value into its **comparison form**, after the string preparation of RFC 4518. Two values are equal when their forms are the same bytes. Equality, ordering and substring filters, compare, modify, unique names and the index keys all use this function. The stored value stays as the client wrote it.

- The value of a request goes through the same function. Only the rules for the first component of a definition differ: the request names only that component.
- The byte order of the forms is the order of the values. So an ordering rule compares the forms of its equality rule. Integers have no limit, and times are compared in UTC.
- A substring rule prepares each text by its place (RFC 4518, 2.6.1) and looks for it in the form of the equality rule.
- The rule is always the one of the stored attribute. A filter for `name` compares `cn` by the rule of `cn`.
- The approximate match is the same as the equality match.
- Characters that are newer than Unicode 3.2 are allowed. RFC 4518, 2.4 prohibits them, but then nobody could search for a value with the sign of the Turkish lira. The other prohibited characters stay prohibited.

A value can have no form, because it has a wrong syntax or a prohibited character:

| Where                | Result                                                    |
|----------------------|-----------------------------------------------------------|
| Value of a filter    | the item is undefined                                     |
| Value of a compare   | `invalidAttributeSyntax`                                  |
| Stored, for a filter | this value gives undefined, another value can still match |
| Stored, for a modify | equal only to the same bytes, so it can be deleted        |
| Stored, for an index | not in the index                                          |

An attribute without an equality rule, such as `jpegPhoto`, has these limits (RFC 4512, 2.5.1): a filter for a value is undefined, a compare gives `inappropriateMatching`, and a modify can add, replace or delete only the whole attribute. The rules for certificates and algorithms (RFC 4523) and `wordMatch`, `keywordMatch` and `directoryStringFirstComponentMatch` are not implemented. For a filter and a compare, an attribute with such a rule has no rule. A modify compares its values by their bytes.

A `>=` or `<=` filter needs an ordering rule. Most standard attributes, such as `cn`, have none, so the item is undefined.

An index key is the comparison form of the equality rule, cut to a fixed length. So an index gives the same result as a scan. When a rule changes, `MetadataPageType` gets a new value and the server builds the indexes again from the entries. The form of an object class or a DN depends on the schema, so the engine must know the own definitions before it opens or builds the indexes.

A filter has three results: true, false and undefined (RFC 4511, 4.5.1.7). Only true returns an entry. `not` of undefined stays undefined.

An extensible filter names the matching rule itself (RFC 4511, 4.5.1.7.7):

- With only an attribute it is an equality filter, and it uses the index. All other forms read the scope.
- With a rule the server compares by this rule in place of the one of the attribute. The rule must fit the syntax of the attribute, or the definition of the attribute must name it. Otherwise the item is undefined, as for an unknown rule.
- With only a rule the server compares every attribute of the entry that the rule fits and that the user may search. Passwords are never among them.
- With `:dn` it also compares the values in the DN of the entry. The user sees this DN with each found entry, so no attribute right applies to it.
- An ordering rule finds the values before the given one. A substring rule reads a Substring Assertion, such as `Al*th` (RFC 4517, 3.3.30).

`matchingRuleUse` in the subschema names the attributes that each rule fits. The server computes it from the definitions.

### Names of Entries

One parser reads DNs by RFC 4514. It gives a list of names, each with a set of types and values. From this list come two texts:

- The **key**: canonical types in lowercase, values in the comparison form of their equality rule, the parts of a name with several values in alphabetical order, and one form of escapes. The tree, the access rules, the lockouts and the root account use only the key.
- The **written name**: as the client wrote it, without the spaces around the types and values, stored in the entry. LDAP and REST return it. An entry below shows the written names of the entries above it.

The key is not a DN. The comparison form of a number, for example, is not a number. So the key has its own Go type (`schema.Key`), nobody parses it, and no client or log shows it. A value in a key has no unescaped comma, so the text of a key alone tells which entry is above another.

- A name with a wrong form, an unknown type, an option, a type that comes twice or a value that its equality rule cannot read is no DN. The result is `invalidDNSyntax`.
- The engine makes the key when it stores an entry, and it gives each entry back with both texts.
- The command that adds or moves an entry takes the written name of the parent from the database when it is applied. A rename that changes only the spelling, such as `uid=ayse` to `uid=Ayse`, also changes the written names of the entries below.
- `entryDN` is the written name. The server makes it for each request and does not store it, like `subschemaSubentry`.
- `creatorsName` and `modifiersName` hold the written name of the user.
- A value of the entry and a value of its name are the same when the equality rule of the attribute says so.
- An access rule names entries with a DN in which `*` stands for any name and `uid=*` for any value of `uid`. A star that belongs to a value is written `\2a`. A rule with a wrong form is refused. A rule with an unknown type matches nothing, because no entry can have such a name. The server logs a warning for it, and the rule works as soon as the schema has the type.

### Checks

The leader checks an entry before the change enters the log, for add, modify and rename:

| Check                                                                              | Result code                 |
|------------------------------------------------------------------------------------|-----------------------------|
| Each object class is known                                                         | `objectClassViolation`      |
| The structural classes form exactly one chain (RFC 4512, 2.4.2)                    | `objectClassViolation`      |
| An abstract class is there only as the superior of another class (RFC 4512, 2.4.1) | `objectClassViolation`      |
| Each required attribute is there, and a class allows each other attribute          | `objectClassViolation`      |
| The structural class does not change                                               | `objectClassModsProhibited` |
| Each attribute is known                                                            | `undefinedAttributeType`    |
| Each value has the syntax of its type                                              | `invalidAttributeSyntax`    |
| A single-valued attribute has one value                                            | `constraintViolation`       |
| Only the server sets the attributes with `NO-USER-MODIFICATION`                    | `constraintViolation`       |

The message names the attribute or the class.

- The server adds the missing superior classes and sets `structuralObjectClass`.
- An attribute with options counts as its type: `cn;lang-tr` satisfies a required `cn`. A subtype does not.
- An operational attribute needs a class that allows it, like `ref`. Only `obaDisabled` and `pwdAccountLockedTime`, which close an account, can be on every entry.
- `extensibleObject` allows every user attribute (RFC 4512, 4.3).
- The server has no DIT content rules, structure rules or name forms, so an entry can have every auxiliary class.
- `posixGroup` is structural, as in RFC 2307. An entry is either a `groupOfNames` or a `posixGroup`, not both.
- A telephone number has the characters of a printable string and at least one digit. RFC 4517, 3.3.31 asks for the format of E.123, which also allows an extension.
- The octets of an image, a fax or a certificate are not examined.

The servers that apply the change do not check the schema again, so an entry that is in the log is always applied.

### Subschema Entry

A client reads the schema at `cn=subschema`, which `subschemaSubentry` names in the root DSE and in each entry (RFC 4512, 4.2 and 5.1). The server makes this entry and the value of `subschemaSubentry` for each request and stores neither.

- The entry has the classes `subentry` and `subschema` and holds `attributeTypes`, `objectClasses`, `matchingRules`, `matchingRuleUse` and `ldapSyntaxes`. The texts are those of the definitions, the own ones included.
- It is no part of the directory tree. Only a search with the entry as base and the scope `base` finds it.
- Every user who is logged in can read it, without a rule. An anonymous client needs a rule for `cn=subschema`, because the names of the own attributes can tell something about the company.
- Nobody can change, delete, rename or add it over LDAP. The result is `unwillingToPerform`.
- `modifyTimestamp` changes with the definitions, so that a client can keep the schema until then. The leader stores the time with the own definitions, and each change gets a later time than the one before. The built-in definitions have a fixed time, which a release that changes them raises. The entry shows the later of the two, so it is the same on all servers and after a restart. When own definitions were added after the date of a release, its changed built-in definitions do not move the time. A client that keeps the schema must then read it again.
