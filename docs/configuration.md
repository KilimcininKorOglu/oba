# Configuration Reference

This document provides a complete reference for all Oba configuration options.

## Configuration File Format

Oba uses YAML configuration files. Generate a default configuration with:

```bash
oba config init > config.yaml
```

## Environment Variable Overrides

Configuration values can be overridden using environment variables following the pattern:

```
OBA_<SECTION>_<KEY>
```

Examples:
- `OBA_SERVER_ADDRESS=:1389`
- `OBA_DIRECTORY_ROOT_PASSWORD=secret`
- `OBA_LOGGING_LEVEL=debug`

## Timezone Configuration

Set the server timezone using the `TZ` environment variable. This affects:
- Log timestamps
- Dashboard date displays
- API response timestamps

Example (Docker Compose):

```yaml
services:
  oba:
    environment:
      - TZ=Europe/Istanbul
```

Example (Shell):

```bash
TZ=Europe/Istanbul ./oba serve --config config.yaml
```

Common timezone values:
- `UTC` - Coordinated Universal Time
- `Europe/Istanbul` - Turkey Time (UTC+3)
- `Europe/London` - British Time
- `America/New_York` - Eastern Time
- `America/Los_Angeles` - Pacific Time
- `Asia/Tokyo` - Japan Time

Note: LDAP timestamps (createTimestamp, modifyTimestamp) are always stored in UTC format per RFC 4517, but displayed in the configured timezone.

## Server Configuration

| Parameter             | Type     | Default | Description                                                                     |
|-----------------------|----------|---------|---------------------------------------------------------------------------------|
| server.address        | string   | ":389"  | LDAP listen address                                                             |
| server.tlsAddress     | string   | ":636"  | LDAPS listen address                                                            |
| server.tlsCert        | string   | ""      | Path to TLS certificate file                                                    |
| server.tlsKey         | string   | ""      | Path to TLS private key file                                                    |
| server.tlsClientCA    | string   | ""      | Path to the CA file that signs the certificates of LDAP clients (SASL EXTERNAL) |
| server.maxConnections | int      | 10000   | Maximum open LDAP and LDAPS connections together (0: no limit)                  |
| server.readTimeout    | duration | 30s     | Longest time for a started message or a TLS handshake to arrive (0: no limit)   |
| server.writeTimeout   | duration | 30s     | Longest time for a client to take one message (0: no limit)                     |
| server.pidFile        | string   | ""      | PID file path (for reload command)                                              |

Above `maxConnections` the server closes a new connection. An LDAP client gets a notice with the result code `busy` first. A connection without a request stays open, so connection pools and persistent searches keep working.

Example:

```yaml
server:
  address: ":389"
  tlsAddress: ":636"
  tlsCert: "/etc/oba/certs/server.crt"
  tlsKey: "/etc/oba/certs/server.key"
  maxConnections: 10000
  readTimeout: 30s
  writeTimeout: 30s
  pidFile: "/var/run/oba.pid"
```

## Directory Configuration

| Parameter              | Type   | Default | Description                                                          |
|------------------------|--------|---------|----------------------------------------------------------------------|
| directory.baseDN       | string | ""      | Base distinguished name                                              |
| directory.rootDN       | string | ""      | Administrator DN                                                     |
| directory.rootPassword | string | ""      | Administrator password                                               |
| directory.schemaFile   | string | ""      | Own attribute types and object classes (`OBA_DIRECTORY_SCHEMA_FILE`) |

Example:

```yaml
directory:
  baseDN: "dc=example,dc=com"
  rootDN: "cn=admin,dc=example,dc=com"
  rootPassword: "${OBA_DIRECTORY_ROOT_PASSWORD}"
```

### Schema

The server checks every new and changed entry against its schema. It refuses, for example, a person without `sn`, a telephone number with letters and an attribute that no object class of the entry allows. The answer names the attribute. The standard attributes and classes of the LDAP RFCs are built in, and the check cannot be turned off.

A company adds its own attributes while the server runs, in the panel (**Schema**) or with the [REST API](REST_API.md#schema-management). Choose a name, a type (text, number, date or yes/no) and an object class. An entry can have the attribute when it also has this class.

- All servers of a cluster know the attribute at once. No restart is needed.
- Only the administrator (`rootDN`) can add and remove attributes.
- An attribute or class that an entry still uses cannot be removed. The answer tells how many entries use it.
- A date has the form of LDAP, such as `20260101000000Z`. A yes/no value is `TRUE` or `FALSE`.

A schema file is the way for full definitions, for example from another product. See `schema.example.ldif`:

```yaml
directory:
  schemaFile: "/etc/oba/schema.ldif"
```

```
attributeTypes: ( 1.3.6.1.4.1.99999.1.1 NAME 'sicilNo' EQUALITY caseIgnoreMatch
  SYNTAX 1.3.6.1.4.1.1466.115.121.1.15 SINGLE-VALUE )
objectClasses: ( 1.3.6.1.4.1.99999.2.1 NAME 'companyEmployee' SUP top AUXILIARY MAY sicilNo )
```

An entry can then have the class `companyEmployee` beside `inetOrgPerson` and the attribute `sicilNo`.

- The server reads the file at the start and again when it changes, and stores the definitions in the directory. In a cluster, one server with the file is enough, and all servers use the definitions.
- A file only adds. It can give a stored class more `MAY` attributes, but it cannot change anything else of a stored definition.
- To remove a definition, delete it from the file first and then remove it in the panel. A file that still has it brings it back.
- A missing file or a file with a wrong form stops the start. While the server runs, and when the definitions contradict the stored ones or name something unknown, the server logs the reason and keeps the stored schema.

## Storage Configuration

| Parameter                  | Type     | Default        | Description                         |
|----------------------------|----------|----------------|-------------------------------------|
| storage.dataDir            | string   | "/var/lib/oba" | Data directory path                 |
| storage.walDir             | string   | ""             | WAL directory (defaults to dataDir) |
| storage.pageSize           | int      | 4096           | Page size in bytes                  |
| storage.bufferPoolSize     | string   | "256MB"        | Buffer pool size                    |
| storage.checkpointInterval | duration | 5m             | Checkpoint interval                 |
| storage.cacheSize          | int      | 10000          | Entry cache size (LRU)              |

Both absolute and relative paths are supported for `dataDir` and `walDir`. Relative paths are resolved from the current working directory.

Example:

```yaml
storage:
  # Absolute path
  dataDir: "/var/lib/oba"
  
  # Or relative path (resolved from current directory)
  # dataDir: "./data"
  
  walDir: "/var/lib/oba/wal"
  pageSize: 4096
  bufferPoolSize: "256MB"
  checkpointInterval: 5m
  cacheSize: 10000
```

### Storage File Layout

Oba creates the following files in the data directory:

| File      | Description                                                                      |
|-----------|----------------------------------------------------------------------------------|
| data.oba  | Page file with the entries that fit one page                                     |
| index.oba | B+ tree indexes for attribute searches, rebuilt after a crash or a format change |
| wal.oba   | All committed entries and changes, the source for every start                    |

### Index Configuration

Oba automatically creates indexes for commonly searched attributes. The following indexes are created by default:

| Attribute                    | Index Type | Description                                      |
|------------------------------|------------|--------------------------------------------------|
| objectClass                  | Equality   | Fast objectClass filtering                       |
| uid                          | Equality   | User identifier lookups                          |
| cn, sn                       | Equality   | Name searches                                    |
| mail                         | Equality   | Email address lookups                            |
| memberOf                     | Equality   | Used only when own definitions add the attribute |
| member, uniqueMember         | Equality   | Group membership queries                         |
| manager, secretary           | Equality   | Links between persons                            |
| owner, roleOccupant, seeAlso | Equality   | Other links between entries                      |

A search uses an equality index for a filter such as `(uid=alice)` and for a text with a known start such as `(cn=ali*)`, in any case of the letters. An AND filter needs one part with an index, an OR filter needs an index for every part. All other filters, for example `(cn=*ali*)`, `(mail=*)` and NOT, read every entry of the scope.

Custom indexes can be created programmatically using the storage engine API.

## Logging Configuration

| Parameter      | Type   | Default  | Description                          |
|----------------|--------|----------|--------------------------------------|
| logging.level  | string | "info"   | Log level: debug, info, warn, error  |
| logging.format | string | "json"   | Log format: text, json               |
| logging.output | string | "stdout" | Output: stdout, stderr, or file path |

Example:

```yaml
logging:
  level: "info"
  format: "json"
  output: "/var/log/oba/oba.log"
```

### Log Levels

| Level | Description                          |
|-------|--------------------------------------|
| debug | Detailed debugging information       |
| info  | General operational information      |
| warn  | Warning conditions                   |
| error | Error conditions requiring attention |

### Persistent Log Storage

Oba supports persistent log storage using ObaDB for querying and exporting logs via REST API.

| Parameter                | Type     | Default | Description                                                                 |
|--------------------------|----------|---------|-----------------------------------------------------------------------------|
| logging.store.enabled    | bool     | false   | Enable persistent log storage                                               |
| logging.store.dbPath     | string   | ""      | Directory of the log database. Without it the storage stays off             |
| logging.store.maxEntries | int      | 100000  | Entries that stay in the database. Older ones move to the archive in groups |
| logging.store.maxAge     | duration | 0       | Older entries move to the archive (0 = no limit)                            |
| logging.store.archiveDir | string   | ""      | Directory of the archive files. Without it the older entries are deleted    |
| logging.store.compress   | bool     | false   | Compress the archive files with gzip                                        |
| logging.store.retainDays | int      | 0       | Archives older than this many days are deleted (0 = never)                  |

The server applies `maxAge` and `retainDays` at its start and then every hour. The age of an archive is the age of its newest entry. With a `maxAge` that is longer than `retainDays`, an archive is deleted as soon as it is written. A change of these settings needs a restart.

Example:

```yaml
logging:
  level: "info"
  format: "json"
  output: "stdout"
  store:
    enabled: true
    dbPath: "/var/lib/oba/log"
    maxEntries: 100000
    maxAge: 7d
    archiveDir: "/var/lib/oba/log/archive"
    compress: true
    retainDays: 30
```

When enabled, logs can be queried and exported via REST API endpoints:
- `GET /api/v1/logs` - Query logs with filtering
- `GET /api/v1/logs/export` - Export logs in various formats

See [REST API Documentation](REST_API.md#log-management) for details.

## Security Configuration

### Passwords Without TLS

| Parameter                   | Type | Default | Environment variable              | Description                                      |
|-----------------------------|------|---------|-----------------------------------|--------------------------------------------------|
| security.allowPlaintextBind | bool | false   | OBA_SECURITY_ALLOW_PLAINTEXT_BIND | Accept passwords on LDAP connections without TLS |

By default a login with a password needs LDAPS or StartTLS, so the server needs a certificate. On a connection without TLS the server answers `confidentialityRequired` and does not check the password. Set `true` only for tests, because everybody on the network path can read the passwords. Anonymous clients and the REST API are not affected.

### Password Policy

| Parameter                                | Type     | Default | Description                         |
|------------------------------------------|----------|---------|-------------------------------------|
| security.passwordPolicy.enabled          | bool     | false   | Enable password policy enforcement  |
| security.passwordPolicy.minLength        | int      | 8       | Minimum password length             |
| security.passwordPolicy.requireUppercase | bool     | true    | Require uppercase letter            |
| security.passwordPolicy.requireLowercase | bool     | true    | Require lowercase letter            |
| security.passwordPolicy.requireDigit     | bool     | true    | Require numeric digit               |
| security.passwordPolicy.requireSpecial   | bool     | false   | Require special character           |
| security.passwordPolicy.maxAge           | duration | 0       | Password expiration (0 = never)     |
| security.passwordPolicy.historyCount     | int      | 0       | Number of old passwords to remember |

Example:

```yaml
security:
  passwordPolicy:
    enabled: true
    minLength: 12
    requireUppercase: true
    requireLowercase: true
    requireDigit: true
    requireSpecial: true
    maxAge: 90d
    historyCount: 5
```

See [Expired Passwords](security.md#expired-passwords) and [Password History](security.md#password-history) for the effect of `maxAge` and `historyCount`.

### Rate Limiting

| Parameter                          | Type     | Default | Description                        |
|------------------------------------|----------|---------|------------------------------------|
| security.rateLimit.enabled         | bool     | false   | Enable rate limiting               |
| security.rateLimit.maxAttempts     | int      | 5       | Max failed attempts before lockout |
| security.rateLimit.lockoutDuration | duration | 15m     | Account lockout duration           |

Example:

```yaml
security:
  rateLimit:
    enabled: true
    maxAttempts: 5
    lockoutDuration: 15m
```

### Encryption at Rest

| Parameter                   | Type   | Default | Description                       |
|-----------------------------|--------|---------|-----------------------------------|
| security.encryption.enabled | bool   | false   | Enable encryption for stored data |
| security.encryption.keyFile | string | ""      | Path to encryption key file       |

Oba uses AES-256-GCM for encryption at rest. The key file must contain exactly 32 bytes (raw binary) or 64 hexadecimal characters.

Example:

```yaml
security:
  encryption:
    enabled: true
    keyFile: "/etc/oba/encryption.key"
```

Generate an encryption key:

```bash
openssl rand -hex 32 > /etc/oba/encryption.key
chmod 600 /etc/oba/encryption.key
```

## ACL Configuration

Oba supports two ACL configuration methods:

### Option 1: External ACL File (Recommended)

Use an external YAML file for ACL rules. This enables hot reload without server restart.

| Parameter | Type   | Default | Description               |
|-----------|--------|---------|---------------------------|
| aclFile   | string | ""      | Path to external ACL file |

```yaml
aclFile: "/etc/oba/acl.yaml"
```

The external ACL file format:

```yaml
version: 1
defaultPolicy: "deny"
rules:
  - target: "*"
    subject: "cn=admin,dc=example,dc=com"
    rights: ["read", "write", "add", "delete", "search", "compare"]
  - target: "ou=users,dc=example,dc=com"
    subject: "authenticated"
    rights: ["read", "search"]
```

Hot reload ACL without restart:

```bash
# Automatic: Changes detected within ~300ms
# Manual: Send SIGHUP signal
kill -SIGHUP $(cat /var/run/oba.pid)
# Or use CLI
oba reload acl
```

### Option 2: Inline ACL (No Hot Reload)

| Parameter         | Type   | Default | Description                 |
|-------------------|--------|---------|-----------------------------|
| acl.defaultPolicy | string | "deny"  | Default policy: allow, deny |
| acl.rules         | array  | []      | List of ACL rules           |

### ACL Rule Structure

The ACL file and the inline rules use the same fields. The first rule that matches decides. The `rootDN` account always has full access.

| Field      | Type     | Description                                                                          |
|------------|----------|--------------------------------------------------------------------------------------|
| target     | string   | DN or "*" for all entries                                                            |
| subject    | string   | Who: DN, DN pattern with "*", "anonymous", "authenticated", "self"                   |
| scope      | string   | base (the target), onelevel (its direct children), subtree (both and below, default) |
| rights     | []string | Operations: read, write, add, delete, search, compare, all, proxy                    |
| attributes | []string | Specific attributes or "*" for all                                                   |
| deny       | bool     | true makes the rule refuse the rights (default: false)                               |

A search returns only entries with the search right and only attributes with the read right. A `self` rule covers `obaDisabled` and `pwdAccountLockedTime` only when it names them. No search returns `userPassword`.

`attributes` takes any name of an attribute or its OID. The rule then holds for all its names and options, such as `cn;lang-tr`, but not for more specific attributes: a rule for `name` does not cover `cn`.

Example:

```yaml
acl:
  defaultPolicy: "deny"
  rules:
    - target: "*"
      subject: "cn=admin,dc=example,dc=com"
      rights: ["read", "write", "add", "delete", "search", "compare"]
    - target: "ou=users,dc=example,dc=com"
      subject: "authenticated"
      rights: ["read", "search"]
      attributes: ["cn", "mail", "uid"]
    - target: "*"
      subject: "anonymous"
      rights: ["search"]
      attributes: ["cn"]
```

## Complete Configuration Example

```yaml
# Oba LDAP Server Configuration

server:
  address: ":389"
  tlsAddress: ":636"
  tlsCert: "/etc/oba/certs/server.crt"
  tlsKey: "/etc/oba/certs/server.key"
  maxConnections: 10000
  readTimeout: 30s
  writeTimeout: 30s

directory:
  baseDN: "dc=example,dc=com"
  rootDN: "cn=admin,dc=example,dc=com"
  rootPassword: "${OBA_DIRECTORY_ROOT_PASSWORD}"

storage:
  dataDir: "/var/lib/oba"
  walDir: "/var/lib/oba/wal"
  pageSize: 4096
  bufferPoolSize: "256MB"
  checkpointInterval: 5m

logging:
  level: "info"
  format: "json"
  output: "/var/log/oba/oba.log"

security:
  passwordPolicy:
    enabled: true
    minLength: 8
    requireUppercase: true
    requireLowercase: true
    requireDigit: true
    requireSpecial: false
    maxAge: 90d
    historyCount: 5
  rateLimit:
    enabled: true
    maxAttempts: 5
    lockoutDuration: 15m

acl:
  defaultPolicy: "deny"
  rules:
    - target: "*"
      subject: "cn=admin,dc=example,dc=com"
      rights: ["read", "write", "add", "delete", "search", "compare"]
    - target: "ou=users,dc=example,dc=com"
      subject: "authenticated"
      rights: ["read", "search"]
```

## Duration Format

Duration values support the following units:

| Unit | Description |
|------|-------------|
| s    | Seconds     |
| m    | Minutes     |
| h    | Hours       |
| d    | Days        |

Examples: `30s`, `5m`, `1h`, `90d`

## REST API Configuration

| Parameter        | Type     | Default | Description                                                                                                                                                     |
|------------------|----------|---------|-----------------------------------------------------------------------------------------------------------------------------------------------------------------|
| rest.enabled     | bool     | false   | Enable REST API                                                                                                                                                 |
| rest.address     | string   | ":8080" | HTTP listen address                                                                                                                                             |
| rest.tlsAddress  | string   | ""      | HTTPS listen address                                                                                                                                            |
| rest.jwtSecret   | string   | ""      | Key that signs the tokens, at least 32 bytes. Empty: the server creates a random key and stores it in the replicated data, so all servers of a cluster share it |
| rest.tokenTTL    | duration | 24h     | JWT token validity period                                                                                                                                       |
| rest.rateLimit   | int      | 100     | Requests per second per IP                                                                                                                                      |
| rest.corsOrigins | []string | ["*"]   | Allowed CORS origins                                                                                                                                            |

Example:

```yaml
rest:
  enabled: true
  address: ":8080"
  tlsAddress: ":8443"
  jwtSecret: "your-secret-key-at-least-32-characters"
  tokenTTL: 24h
  rateLimit: 100
  corsOrigins:
    - "https://app.example.com"
```

Generate a JWT secret:

```bash
openssl rand -hex 32
```

See [REST API Documentation](REST_API.md) for endpoint details.

## Cluster Configuration

| Parameter                | Type   | Default | Environment variable          | Description                                                                                  |
|--------------------------|--------|---------|-------------------------------|----------------------------------------------------------------------------------------------|
| cluster.enabled          | bool   | false   | OBA_CLUSTER_ENABLED           | Open the cluster port                                                                        |
| cluster.listen           | string | ":4445" | OBA_CLUSTER_LISTEN            | Address of the cluster port                                                                  |
| cluster.address          | string | ""      | OBA_CLUSTER_ADDRESS           | Where the other servers reach this one (default: its address in `peers`)                     |
| cluster.caCert           | string | ""      | OBA_CLUSTER_CA_CERT           | Certificate of the cluster authority                                                         |
| cluster.cert             | string | ""      | OBA_CLUSTER_CERT              | Certificate of this server, which names its ID                                               |
| cluster.key              | string | ""      | OBA_CLUSTER_KEY               | Private key of this server                                                                   |
| cluster.join             | bool   | false   | OBA_CLUSTER_JOIN              | A new server waits until a cluster adds it                                                   |
| cluster.peers            | list   | []      | OBA_CLUSTER_PEERS             | First members of a new cluster: `id` and `addr`, in the variable `1=node1:4445,2=node2:4445` |
| cluster.snapshotInterval | int    | 10000   | OBA_CLUSTER_SNAPSHOT_INTERVAL | Shorten the replicated log after this number of entries                                      |

`cluster.peers` counts only at the very first start. Later changes of the members go through the [REST API](REST_API.md#cluster-management). A server without `peers` and without `join` starts a cluster of one member, to which others can be added.

Create the certificates with `oba cluster init-ca` and `oba cluster issue-cert`. See [Cluster Mode](cluster.md).

## Hot Reload Configuration

Oba supports hot reload for many configuration settings without server restart. Changes can be applied automatically via file watcher or through REST API.

### Hot-Reloadable Settings

| Section                   | Settings                                        | Method          |
|---------------------------|-------------------------------------------------|-----------------|
| `logging`                 | `level`, `format`                               | File / REST API |
| `server`                  | `maxConnections`, `readTimeout`, `writeTimeout` | File / REST API |
| `server`                  | `tlsCert`, `tlsKey`, `tlsClientCA`              | File / REST API |
| `security.rateLimit`      | `enabled`, `maxAttempts`, `lockoutDuration`     | File / REST API |
| `security.passwordPolicy` | All fields                                      | File / REST API |
| `rest`                    | `rateLimit`, `tokenTTL`, `corsOrigins`          | File / REST API |
| `aclFile` (external)      | All ACL rules and default policy                | File / REST API |

### Settings Requiring Restart

| Section     | Settings                                         | Reason                    |
|-------------|--------------------------------------------------|---------------------------|
| `server`    | `address`, `tlsAddress`                          | Listener binding          |
| `directory` | `baseDN`, `rootDN`, `rootPassword`, `schemaFile` | Core identity, schema     |
| `storage`   | `dataDir`, `pageSize`, `bufferPoolSize`          | Storage engine init       |
| `rest`      | `enabled`, `address`, `jwtSecret`                | Server binding / security |
| `security`  | `allowPlaintextBind`, `encryption`               | LDAP logins, storage      |
| `logging`   | `output`, `store`                                | Log file and log database |
| `cluster`   | All (a renewed certificate needs none)           | Cluster port              |

### Automatic File Watcher

When a config file is specified, Oba automatically watches for changes:

- Poll interval: 100ms
- Debounce: 200ms (waits for file write to complete)
- Validation: New config is validated before applying
- Precedence: Command line flags and environment variables stay stronger than the file after a reload

```bash
# Start server with config file (enables file watcher)
oba serve --config /etc/oba/config.yaml
```

Log output when config changes:

```
{"level":"info","msg":"config changed, applying hot-reloadable settings"}
{"level":"info","msg":"log level changed","old":"info","new":"debug"}
{"level":"info","msg":"max connections changed","old":1000,"new":5000}
{"level":"info","msg":"config reload completed"}
```

### REST API Hot Reload

Update configuration via REST API (requires admin authentication):

```bash
# Get current config
curl http://localhost:8080/api/v1/config \
  -H "Authorization: Bearer $TOKEN"

# Update logging level
curl -X PATCH http://localhost:8080/api/v1/config/logging \
  -H "Authorization: Bearer $TOKEN" \
  -H "Content-Type: application/json" \
  -d '{"level": "debug"}'

# Update rate limit settings
curl -X PATCH http://localhost:8080/api/v1/config/security.ratelimit \
  -H "Authorization: Bearer $TOKEN" \
  -H "Content-Type: application/json" \
  -d '{"enabled": true, "maxAttempts": 3, "lockoutDuration": "10m"}'
```

The server stores each change in its database, so the change stays active after a restart. It also writes the change to the config file at once and rewrites only the lines of the changed settings. Comments and `${VAR}` references stay.

The answer has `"saved": false` and a `saveError` when the server cannot write the file. The change is then active and stored, and only the file is behind.

An edit of the file is also a change, while the server runs and while it is stopped. The last change of a setting counts, no matter where it was made.

See [REST API Documentation](REST_API.md#config-management) for all config endpoints.

### Settings in a Cluster

The hot-reloadable settings and the access rules are part of the replicated data. A change through the REST API of any member is active on all members. The files of the members give a value until its first change through the REST API. After that change they have no effect, because the files of the members can differ.

## Validating Configuration

Validate your configuration file before starting the server:

```bash
oba config validate --config /etc/oba/config.yaml
```

Show the effective configuration (with environment overrides applied):

```bash
oba config show --config /etc/oba/config.yaml
```
