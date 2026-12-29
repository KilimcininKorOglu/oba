# Operations Guide

This guide covers day-to-day operational procedures for managing an Oba LDAP server.

## Server Management

### Starting the Server

```bash
# Start with default settings
oba serve

# Start with configuration file
oba serve --config /etc/oba/config.yaml

# Start with command-line overrides
oba serve --address :1389 --tls-address :1636 --data-dir /data/oba
```

### Stopping the Server

Oba handles graceful shutdown on SIGTERM and SIGINT signals:

```bash
# If running as systemd service
sudo systemctl stop oba

# If running in foreground
# Press Ctrl+C or send SIGTERM
kill -TERM $(pidof oba)
```

A change that already runs is completed and answered. Searches stop and waiting requests are dropped. Each LDAP client gets a Notice of Disconnection with the result `unavailable`, so idle clients do not delay the stop.

### Checking Server Status

```bash
# Systemd service status
sudo systemctl status oba

# Test LDAP connectivity
ldapsearch -x -H ldap://localhost:389 -b "" -s base "(objectClass=*)" namingContexts

# Check version
oba version
```

## User Management

The LDAP commands in this guide use StartTLS (`-ZZ`), because the server refuses a password on a connection without TLS. See [Passwords Without TLS](configuration.md#passwords-without-tls).

`oba user` works on the data directory of a stopped server. The rules of the server hold for it too: the parent entry must exist, and a user must be below `ou=users`. The first start of the server creates the base entries. The command refuses to change the data of a cluster member. Use LDAP or the REST API there.

Give each `oba user` command the configuration of the server with `--config /etc/oba/config.yaml`. The command then finds the data directory and the key of an encrypted database, and holds to the password policy. Without `--config` it uses `/var/lib/oba` or the directory of `--data-dir`, and cannot open an encrypted database.

### Adding Users

```bash
# Add user with password prompt
oba user add --dn "uid=alice,ou=users,dc=example,dc=com" --password

# Using ldapadd
ldapadd -x -H ldap://localhost:389 -ZZ -D "cn=admin,dc=example,dc=com" -W << EOF
dn: uid=alice,ou=users,dc=example,dc=com
objectClass: inetOrgPerson
objectClass: organizationalPerson
objectClass: person
uid: alice
cn: Alice Smith
sn: Smith
mail: alice@example.com
userPassword: secret123
EOF
```

The server stores only a hash of the password.

A person needs a name (`cn`) and a surname (`sn`). `oba user add` sets both to the value that names the entry, here `alice`. Change them later over LDAP, the REST API or the web panel.

### Listing Users

```bash
# Using oba CLI
oba user list --base "ou=users,dc=example,dc=com"

# Using ldapsearch
ldapsearch -x -H ldap://localhost:389 -ZZ \
  -D "cn=admin,dc=example,dc=com" -W \
  -b "ou=users,dc=example,dc=com" \
  "(objectClass=inetOrgPerson)" cn mail uid
```

### Modifying Users

```bash
# Using ldapmodify
ldapmodify -x -H ldap://localhost:389 -ZZ -D "cn=admin,dc=example,dc=com" -W << EOF
dn: uid=alice,ou=users,dc=example,dc=com
changetype: modify
replace: mail
mail: alice.smith@example.com
EOF
```

### Deleting Users

```bash
# Using oba CLI
oba user delete --dn "uid=alice,ou=users,dc=example,dc=com"

# Using ldapdelete
ldapdelete -x -H ldap://localhost:389 -ZZ \
  -D "cn=admin,dc=example,dc=com" -W \
  "uid=alice,ou=users,dc=example,dc=com"
```

### Password Management

```bash
# Change user password
oba user passwd --dn "uid=alice,ou=users,dc=example,dc=com"

# Lock user account
oba user lock --dn "uid=alice,ou=users,dc=example,dc=com"

# Unlock user account
oba user unlock --dn "uid=alice,ou=users,dc=example,dc=com"
```

## Advanced LDAP Operations

### ModifyDN (Rename/Move Entry)

Rename an entry or move it to a different location in the directory tree:

```bash
# Rename an entry (change RDN)
ldapmodrdn -x -H ldap://localhost:389 -ZZ \
  -D "cn=admin,dc=example,dc=com" -W \
  "uid=alice,ou=users,dc=example,dc=com" "uid=alice.smith"

# Move an entry to a different parent
ldapmodrdn -x -H ldap://localhost:389 -ZZ \
  -D "cn=admin,dc=example,dc=com" -W \
  -s "ou=managers,dc=example,dc=com" \
  "uid=alice,ou=users,dc=example,dc=com" "uid=alice"
```

### Compare Operation

Compare an attribute value without retrieving the entry:

```bash
# Compare returns true (exit code 6) or false (exit code 5)
ldapcompare -x -H ldap://localhost:389 -ZZ \
  -D "cn=admin,dc=example,dc=com" -W \
  "uid=alice,ou=users,dc=example,dc=com" "mail:alice@example.com"
```

### Extended Operations

#### Cancel (RFC 3909)

A client can stop its own search or a request that still waits. The canceled operation ends with the result `canceled` (118). A change that already runs is completed, and the cancel request gets `tooLate` (120). `ldapsearch` sends this request with `-E '!cancel'` when the user interrupts it.

#### Password Modify (RFC 3062)

Change a user's password using the Password Modify extended operation. The connection must use TLS, through LDAPS or StartTLS (`-ZZ`), so the server needs a certificate. See [TLS Configuration](security.md#tls-configuration). Without TLS the server answers `confidentialityRequired` and changes nothing.

```bash
# Change own password. -A asks for the old password, -S for the new one
ldappasswd -x -H ldap://localhost:389 -ZZ \
  -D "uid=alice,ou=users,dc=example,dc=com" -W -A -S

# Admin changes user password
ldappasswd -x -H ldap://localhost:389 -ZZ \
  -D "cn=admin,dc=example,dc=com" -W \
  -S "uid=alice,ou=users,dc=example,dc=com"

# Admin resets user password. The server generates and shows a new one
ldappasswd -x -H ldap://localhost:389 -ZZ \
  -D "cn=admin,dc=example,dc=com" -W \
  "uid=alice,ou=users,dc=example,dc=com"

# Change an expired password. There is no login, so the old password is required
ldappasswd -x -H ldap://localhost:389 -ZZ \
  -A -S "uid=alice,ou=users,dc=example,dc=com"
```

- The user needs the `write` right on `userPassword`, and the password policy applies.
- Without a login the request must name the user and hold the old password. The change then has the rights of that user.
- When the client sends the old password, it must be right. A wrong one counts as a failed login.
- The new password replaces all passwords of the user.
- `rootDN` has its password in the configuration file, so this operation cannot change it.

#### Who Am I (RFC 4532)

Check the current authenticated identity:

```bash
ldapwhoami -x -H ldap://localhost:389 -ZZ \
  -D "uid=alice,ou=users,dc=example,dc=com" -W
# Returns: dn:uid=alice,ou=users,dc=example,dc=com
```

### Paged Search Results

For large result sets, use paged search to retrieve results in chunks:

```bash
# Search with page size of 100
ldapsearch -x -H ldap://localhost:389 -ZZ \
  -D "cn=admin,dc=example,dc=com" -W \
  -b "ou=users,dc=example,dc=com" \
  -E pr=100/noprompt \
  "(objectClass=person)" cn mail
```

### Sorted Search Results

The server can sort a result. Name the ordering rule for text attributes such as `cn`, `sn` and `mail`, because their definitions have none:

```bash
# Sort by surname, then by the highest uidNumber
ldapsearch -x -H ldap://localhost:389 -ZZ \
  -D "cn=admin,dc=example,dc=com" -W \
  -b "ou=users,dc=example,dc=com" \
  -E '!sss=sn:caseIgnoreOrderingMatch/-uidNumber' \
  "(objectClass=person)" cn sn
```

## Configuration Management

### Viewing Configuration

```bash
# Show effective configuration
oba config show --config /etc/oba/config.yaml

# Show in JSON format
oba config show --config /etc/oba/config.yaml --format json
```

### Validating Configuration

```bash
oba config validate --config /etc/oba/config.yaml
```

### Generating Default Configuration

```bash
oba config init > /etc/oba/config.yaml
```

### Applying Configuration Changes

Many configuration settings support hot reload without server restart.

#### Hot-Reloadable Settings

| Setting                     | Hot Reload | Method                  |
|-----------------------------|------------|-------------------------|
| `logging.level`             | Yes        | File watcher / REST API |
| `logging.format`            | Yes        | File watcher / REST API |
| `server.maxConnections`     | Yes        | File watcher / REST API |
| `server.readTimeout`        | Yes        | File watcher / REST API |
| `server.writeTimeout`       | Yes        | File watcher / REST API |
| `server.tlsCert/tlsKey`     | Yes        | File watcher / REST API |
| `server.tlsClientCA`        | Yes        | File watcher / REST API |
| `security.rateLimit.*`      | Yes        | File watcher / REST API |
| `security.passwordPolicy.*` | Yes        | File watcher / REST API |
| `rest.rateLimit`            | Yes        | File watcher / REST API |
| `rest.tokenTTL`             | Yes        | File watcher / REST API |
| `rest.corsOrigins`          | Yes        | File watcher / REST API |
| `aclFile` (external)        | Yes        | File watcher / REST API |
| `server.address`            | No         | Requires restart        |
| `directory.*`               | No         | Requires restart        |
| `storage.*`                 | No         | Requires restart        |

#### Automatic Hot Reload (File Watcher)

When config file is specified, changes are detected automatically:

```bash
# Edit config file - changes applied within ~300ms
vim /etc/oba/config.yaml

# Check logs for reload confirmation
tail -f /var/log/oba/oba.log | grep "config"
# {"level":"info","msg":"config changed, applying hot-reloadable settings"}
# {"level":"info","msg":"log level changed","old":"info","new":"debug"}
# {"level":"info","msg":"config reload completed"}
```

#### Hot Reload via REST API

Update configuration through REST API (requires admin authentication):

```bash
# Get JWT token
TOKEN=$(curl -s -X POST http://localhost:8080/api/v1/auth/bind \
  -H "Content-Type: application/json" \
  -d '{"dn":"cn=admin,dc=example,dc=com","password":"admin"}' \
  | grep -o '"token":"[^"]*"' | cut -d'"' -f4)

# View current config
curl http://localhost:8080/api/v1/config \
  -H "Authorization: Bearer $TOKEN"

# Update log level
curl -X PATCH http://localhost:8080/api/v1/config/logging \
  -H "Authorization: Bearer $TOKEN" \
  -H "Content-Type: application/json" \
  -d '{"level": "debug"}'

# Update server settings
curl -X PATCH http://localhost:8080/api/v1/config/server \
  -H "Authorization: Bearer $TOKEN" \
  -H "Content-Type: application/json" \
  -d '{"maxConnections": 5000, "readTimeout": "60s"}'

# Update rate limit
curl -X PATCH http://localhost:8080/api/v1/config/security.ratelimit \
  -H "Authorization: Bearer $TOKEN" \
  -H "Content-Type: application/json" \
  -d '{"enabled": true, "maxAttempts": 3}'
```

The server saves each change to the config file at once. The answer has `"saved": false` when it cannot, for example for a read-only file.

#### Settings Requiring Restart

For non-hot-reloadable settings:

```bash
# Validate new configuration first
oba config validate --config /etc/oba/config.yaml

# Restart the server
sudo systemctl restart oba
```

### Reloading ACL Without Restart

If using an external ACL file (`aclFile` config option), ACL rules can be reloaded without restarting the server:

```bash
# Automatic reload: Edit the ACL file
# Changes are detected automatically within ~300ms

# Manual reload via CLI
oba reload acl

# Manual reload via signal
kill -SIGHUP $(cat /var/run/oba.pid)

# Reload via REST API
curl -X POST http://localhost:8080/api/v1/acl/reload \
  -H "Authorization: Bearer $TOKEN"
```

### ACL Management via REST API

Manage ACL rules dynamically through REST API:

```bash
# View current ACL
curl http://localhost:8080/api/v1/acl \
  -H "Authorization: Bearer $TOKEN"

# Add a new rule
curl -X POST http://localhost:8080/api/v1/acl/rules \
  -H "Authorization: Bearer $TOKEN" \
  -H "Content-Type: application/json" \
  -d '{
    "rule": {
      "target": "ou=groups,dc=example,dc=com",
      "subject": "authenticated",
      "rights": ["read", "search"]
    }
  }'

# Update a rule
curl -X PUT http://localhost:8080/api/v1/acl/rules/1 \
  -H "Authorization: Bearer $TOKEN" \
  -H "Content-Type: application/json" \
  -d '{
    "target": "ou=users,dc=example,dc=com",
    "subject": "authenticated",
    "rights": ["read", "write", "search"]
  }'

# Delete a rule
curl -X DELETE http://localhost:8080/api/v1/acl/rules/2 \
  -H "Authorization: Bearer $TOKEN"
```

The server saves each change to the ACL file at once. The answer has `"saved": false` when it cannot, for example for inline rules.

Check reload status in logs:

```bash
grep "ACL" /var/log/oba/oba.log | tail -5
# {"level":"info","msg":"ACL file changed, reloading",...}
# {"level":"info","msg":"ACL reloaded successfully","rules":5,...}
```

## Monitoring

### Web Dashboard

The web admin panel provides real-time monitoring at `http://localhost:3000`:

Dashboard displays:
- Server status and uptime
- Active connections and total requests
- Storage statistics (entries, indexes, pages)
- Security metrics (locked/disabled accounts, failed logins)
- System resources (memory, goroutines, GC)
- LDAP operation counts (binds, searches, adds, modifies, deletes)
- Recent activity feed

Dashboard auto-refreshes every 5 seconds.

### REST API Statistics

Get detailed statistics via REST API:

```bash
curl -H "Authorization: Bearer $TOKEN" http://localhost:8080/api/v1/stats
```

Response includes storage, security, system, and operation metrics.

### Log Analysis

```bash
# View recent logs (systemd)
sudo journalctl -u oba -f

# View log file
tail -f /var/log/oba/oba.log

# Parse JSON logs with jq
tail -f /var/log/oba/oba.log | jq '.'

# Filter by log level
tail -f /var/log/oba/oba.log | jq 'select(.level == "error")'
```

### Connection Monitoring

```bash
# Count active connections
netstat -an | grep :389 | grep ESTABLISHED | wc -l

# Monitor connection rate
watch -n 1 'netstat -an | grep :389 | grep ESTABLISHED | wc -l'
```

### Resource Monitoring

```bash
# Memory usage
ps aux | grep oba

# Detailed process info
top -p $(pidof oba)

# File descriptors
ls -la /proc/$(pidof oba)/fd | wc -l
```

## Maintenance Tasks

### Database Maintenance

The storage engine performs automatic maintenance, but you can trigger manual operations:

```bash
# Checkpoint (replace the WAL with a compact copy of the entries)
# This happens automatically based on checkpointInterval

# Compact database (reclaim space)
# Performed during backup operations
```

### Log Rotation

Configure logrotate for Oba logs. Create `/etc/logrotate.d/oba`:

```
/var/log/oba/*.log {
    daily
    rotate 14
    compress
    delaycompress
    missingok
    notifempty
    create 0640 oba oba
    postrotate
        systemctl reload oba > /dev/null 2>&1 || true
    endscript
}
```

### Disk Space Management

Monitor disk usage for data and log directories:

```bash
# Check data directory size
du -sh /var/lib/oba

# Check log directory size
du -sh /var/log/oba

# Check WAL size
du -sh /var/lib/oba/wal
```

## Health Checks

### Basic Health Check

```bash
#!/bin/bash
# health-check.sh

LDAP_HOST="localhost"
LDAP_PORT="389"

if ldapsearch -x -H "ldap://${LDAP_HOST}:${LDAP_PORT}" -b "" -s base "(objectClass=*)" > /dev/null 2>&1; then
    echo "OK"
    exit 0
else
    echo "FAIL"
    exit 1
fi
```

### Comprehensive Health Check

```bash
#!/bin/bash
# comprehensive-health-check.sh

LDAP_HOST="localhost"
LDAP_PORT="389"
ADMIN_DN="cn=admin,dc=example,dc=com"
BASE_DN="dc=example,dc=com"

# Check LDAP connectivity
echo -n "LDAP connectivity: "
if ldapsearch -x -H "ldap://${LDAP_HOST}:${LDAP_PORT}" -b "" -s base > /dev/null 2>&1; then
    echo "OK"
else
    echo "FAIL"
    exit 1
fi

# Check process is running
echo -n "Process running: "
if pidof oba > /dev/null; then
    echo "OK"
else
    echo "FAIL"
    exit 1
fi

# Check disk space
echo -n "Disk space: "
USAGE=$(df /var/lib/oba | tail -1 | awk '{print $5}' | tr -d '%')
if [ "$USAGE" -lt 90 ]; then
    echo "OK (${USAGE}% used)"
else
    echo "WARNING (${USAGE}% used)"
fi

echo "All checks passed"
exit 0
```

## Scheduled Tasks

### Cron Jobs

Example crontab entries:

```cron
# Daily backup at 2 AM (timestamp added automatically)
0 2 * * * /usr/local/bin/oba backup --data-dir /var/lib/oba --output /backup/oba.bak --compress

# Weekly full backup on Sunday
0 3 * * 0 /usr/local/bin/oba backup --data-dir /var/lib/oba --output /backup/oba-full.bak --compress

# Daily incremental backup
0 2 * * 1-6 /usr/local/bin/oba backup --data-dir /var/lib/oba --incremental --output /backup/oba-incr.bak

# Health check every 5 minutes
*/5 * * * * /usr/local/bin/health-check.sh || /usr/local/bin/alert.sh
```

## Scaling Considerations

### Connection Limits

Adjust `maxConnections` based on expected load:

```yaml
server:
  maxConnections: 10000
```

Ensure system limits support the configured value:

```bash
# Check current limits
ulimit -n

# Set in systemd service
# LimitNOFILE=65536
```

### Buffer Pool Sizing

Adjust `bufferPoolSize` based on available memory:

```yaml
storage:
  bufferPoolSize: "1GB"  # For servers with 4GB+ RAM
```

### Checkpoint Interval

Every commit is on disk in `wal.oba` before the client gets its answer. After a crash or a power failure, the next start reads all committed entries back from that file. A checkpoint replaces `wal.oba` with a compact copy of the current entries, so the file does not grow with every change.

```yaml
storage:
  checkpointInterval: 5m  # Default, good for most workloads
```

- Shorter intervals: Smaller WAL and faster start, more I/O overhead
- Longer intervals: Less I/O overhead, larger WAL and slower start

A checkpoint writes the whole database once and needs that much free disk space for a moment. It does not run when nothing changed.

If the start fails with `WAL file is corrupted`, check the encryption key first. Oba does not change the file in that case. If the key is correct, the file is damaged: restore the last backup.

## Log Management

### Log Storage

Oba can store logs in a persistent database for querying via REST API:

```yaml
logging:
  level: "info"
  format: "json"
  output: "stdout"
  store:
    enabled: true
    dbPath: "./data/log"
    maxEntries: 100000      # Max entries in active database
    maxAge: 7d              # Archive entries older than this (0 = no limit)
    archiveDir: "./data/log/archive"
    compress: true          # Gzip compress archives
    retainDays: 90          # Delete archives older than this (0 = keep forever)
```

### Querying Logs

```bash
# Get recent logs
curl -H "Authorization: Bearer $TOKEN" \
  "http://localhost:8080/api/v1/logs?limit=100"

# Filter by level
curl -H "Authorization: Bearer $TOKEN" \
  "http://localhost:8080/api/v1/logs?level=error"

# Filter by source
curl -H "Authorization: Bearer $TOKEN" \
  "http://localhost:8080/api/v1/logs?source=ldap"

# Filter by user
curl -H "Authorization: Bearer $TOKEN" \
  "http://localhost:8080/api/v1/logs?user=admin"

# Search in messages
curl -H "Authorization: Bearer $TOKEN" \
  "http://localhost:8080/api/v1/logs?search=failed"

# Time range
curl -H "Authorization: Bearer $TOKEN" \
  "http://localhost:8080/api/v1/logs?start_time=2024-01-01T00:00:00Z&end_time=2024-01-02T00:00:00Z"

# Include archived logs
curl -H "Authorization: Bearer $TOKEN" \
  "http://localhost:8080/api/v1/logs?include_archive=true"
```

### Log Statistics

```bash
curl -H "Authorization: Bearer $TOKEN" \
  http://localhost:8080/api/v1/logs/stats

# Response
{
  "total_entries": 15234,
  "max_entries": 100000,
  "by_level": {
    "debug": 5000,
    "info": 8000,
    "warn": 2000,
    "error": 234
  },
  "oldest_entry": "2024-01-15T10:00:00Z",
  "newest_entry": "2024-01-20T15:30:00Z"
}
```

### Log Archiving

When `maxEntries` is exceeded, old logs are automatically archived to gzip-compressed JSON files. The server moves them in groups of a tenth of `maxEntries`, but at least 100, or `maxEntries` when that is less than 100. The database can hold that many entries more than the limit.

At its start and then every hour, the server also archives the entries that are older than `maxAge` and deletes the archives that are older than `retainDays`. In a cluster, each server does this for its own logs (see [Server Logs](cluster.md#server-logs)).

#### List Archives

```bash
curl -H "Authorization: Bearer $TOKEN" \
  http://localhost:8080/api/v1/logs/archives

# Response
{
  "archives": [
    {
      "name": "logs_20240115_100000_20240118_235959.json.gz",
      "path": "/var/lib/oba/log/archive/logs_20240115_100000_20240118_235959.json.gz",
      "size": 1048576,
      "start_time": "2024-01-15T10:00:00Z",
      "end_time": "2024-01-18T23:59:59Z",
      "count": 50000,
      "compressed": true
    }
  ],
  "count": 1
}
```

#### Archive Statistics

```bash
curl -H "Authorization: Bearer $TOKEN" \
  http://localhost:8080/api/v1/logs/archives/stats

# Response
{
  "enabled": true,
  "archive_count": 5,
  "total_size": 5242880,
  "total_entries": 250000,
  "oldest_archive": "2024-01-01T00:00:00Z",
  "newest_archive": "2024-01-15T00:00:00Z"
}
```

#### Manual Archive

Force immediate archiving of all current logs:

```bash
curl -X POST -H "Authorization: Bearer $TOKEN" \
  http://localhost:8080/api/v1/logs/archive

# Response
{
  "success": true,
  "archive": {
    "name": "logs_20240120_000000_20240120_153000.json.gz",
    "count": 15234
  }
}
```

#### Cleanup Old Archives

The server removes archives older than `retainDays` every hour. To remove them at once:

```bash
curl -X POST -H "Authorization: Bearer $TOKEN" \
  http://localhost:8080/api/v1/logs/archives/cleanup

# Response
{
  "success": true,
  "deleted": 3
}
```

### Exporting Logs

```bash
# Export as JSON
curl -H "Authorization: Bearer $TOKEN" \
  "http://localhost:8080/api/v1/logs/export?format=json" > logs.json

# Export as CSV
curl -H "Authorization: Bearer $TOKEN" \
  "http://localhost:8080/api/v1/logs/export?format=csv" > logs.csv

# Export as JSONL (newline-delimited JSON)
curl -H "Authorization: Bearer $TOKEN" \
  "http://localhost:8080/api/v1/logs/export?format=jsonl" > logs.jsonl
```

### Clearing Logs

```bash
# Clear all logs from active database (archives are preserved)
curl -X DELETE -H "Authorization: Bearer $TOKEN" \
  http://localhost:8080/api/v1/logs
```
