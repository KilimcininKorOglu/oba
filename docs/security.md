# Security Guide

This guide covers security best practices for deploying and operating Oba LDAP server.

## TLS Configuration

### Enabling LDAPS (TLS)

TLS is essential for protecting LDAP traffic. Configure TLS in your configuration file:

```yaml
server:
  address: ":389"      # Plain LDAP and StartTLS
  tlsAddress: ":636"   # LDAPS
  tlsCert: "/etc/oba/certs/server.crt"
  tlsKey: "/etc/oba/certs/server.key"
```

The server refuses a login with a password on a connection without TLS with `confidentialityRequired` (RFC 4513). `security.allowPlaintextBind: true` turns this off. The Docker setups of this repository use it, because they have no certificate for LDAP. Do not use it in production.

### StartTLS

StartTLS allows upgrading a plain LDAP connection to TLS. This is useful when you want to use a single port for both plain and encrypted connections.

```bash
# Connect using StartTLS
ldapsearch -x -H ldap://localhost:389 -ZZ \
  -D "cn=admin,dc=example,dc=com" -W \
  -b "dc=example,dc=com" "(objectClass=*)"
```

The `-ZZ` flag requires StartTLS to succeed. Use `-Z` to attempt StartTLS but continue if it fails.

**Note:** StartTLS is automatically supported when TLS certificates are configured. No additional configuration is required. The root DSE then lists `1.3.6.1.4.1.1466.20037` in `supportedExtension`. A user who logged in before StartTLS stays logged in.

### Login with a Certificate

A program can log in with a certificate instead of a password (SASL `EXTERNAL`, RFC 4513). Name the CA that signs these certificates:

```yaml
server:
  tlsClientCA: "/etc/oba/certs/client-ca.crt"
```

The subject of the certificate must be the DN of the entry. A certificate lists the parts from the top of the tree down to the entry:

```bash
openssl req -new -newkey rsa:3072 -nodes -keyout backup.key -out backup.csr \
  -subj "/DC=com/DC=example/OU=services/UID=backup"
printf 'extendedKeyUsage=clientAuth\n' > client.ext
openssl x509 -req -days 365 -in backup.csr -CA client-ca.crt -CAkey client-ca.key \
  -CAcreateserial -extfile client.ext -out backup.crt

LDAPTLS_CERT=backup.crt LDAPTLS_KEY=backup.key LDAPTLS_CACERT=server-ca.crt \
  ldapwhoami -Y EXTERNAL -H ldaps://ldap.example.com:636
```

- The entry `uid=backup,ou=services,dc=example,dc=com` must exist, and it must not be disabled or locked by an administrator. The root account cannot log in with a certificate.
- Use a CA only for this purpose, because each certificate it signs is a login.
- The server reads no revocation list. To stop a certificate, disable or delete the entry.
- A client without a certificate can still log in with a password. A certificate of another CA ends the handshake.

On a TLS connection the server also accepts SASL `PLAIN` (RFC 4616). The user name is then the DN of the entry.

### Generating Self-Signed Certificates

For testing environments:

```bash
# Generate private key
openssl genrsa -out server.key 4096

# Generate certificate signing request
openssl req -new -key server.key -out server.csr \
  -subj "/CN=ldap.example.com/O=Example Inc/C=US"

# Generate self-signed certificate
openssl x509 -req -days 365 -in server.csr -signkey server.key -out server.crt

# Set permissions
chmod 600 server.key
chmod 644 server.crt
```

### Using Let's Encrypt Certificates

For production environments:

```bash
# Install certbot
sudo apt install certbot

# Obtain certificate
sudo certbot certonly --standalone -d ldap.example.com

# Configure Oba to use Let's Encrypt certificates
# server:
#   tlsCert: "/etc/letsencrypt/live/ldap.example.com/fullchain.pem"
#   tlsKey: "/etc/letsencrypt/live/ldap.example.com/privkey.pem"
```

### TLS Version Requirements

Oba enforces TLS 1.2 as the minimum version by default. The supported cipher suites are:

| Cipher Suite                                  | TLS Version |
|-----------------------------------------------|-------------|
| TLS_ECDHE_ECDSA_WITH_AES_256_GCM_SHA384       | TLS 1.2     |
| TLS_ECDHE_RSA_WITH_AES_256_GCM_SHA384         | TLS 1.2     |
| TLS_ECDHE_ECDSA_WITH_AES_128_GCM_SHA256       | TLS 1.2     |
| TLS_ECDHE_RSA_WITH_AES_128_GCM_SHA256         | TLS 1.2     |
| TLS_ECDHE_ECDSA_WITH_CHACHA20_POLY1305_SHA256 | TLS 1.2     |
| TLS_ECDHE_RSA_WITH_CHACHA20_POLY1305_SHA256   | TLS 1.2     |

TLS 1.3 cipher suites are automatically managed by Go.

## Password Security

### Password Policy Configuration

Enable and configure password policy:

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

## Encryption at Rest

Oba supports encryption at rest using AES-256-GCM to protect stored data.

### Configuration

```yaml
security:
  encryption:
    enabled: true
    keyFile: "/etc/oba/encryption.key"
```

### Key Generation

Generate a 256-bit encryption key:

```bash
# Generate key file (hex format)
openssl rand -hex 32 > /etc/oba/encryption.key

# Set secure permissions
chmod 600 /etc/oba/encryption.key
chown oba:oba /etc/oba/encryption.key
```

### Key Format

The key file must contain exactly:
- 32 bytes of raw binary data, OR
- 64 hexadecimal characters

### Key Rotation

To rotate the encryption key:

1. Stop the server
2. Export the entries to an LDIF file, which is not encrypted
3. Replace the key file
4. Move the old data away and restore the entries
5. Start the server and check it
6. Delete the LDIF file, the old data and the old key

```bash
# Export the entries. The configuration names the data directory and the key.
oba backup --config /etc/oba/config.yaml --format ldif --output /backup/data.ldif --no-timestamp

# Replace the key and keep the old one until the end
mv /etc/oba/encryption.key /etc/oba/encryption.key.old
(umask 077 && openssl rand -hex 32 > /etc/oba/encryption.key)

# Move the old data away and restore
mv /var/lib/oba /var/lib/oba.old
oba restore --config /etc/oba/config.yaml --format ldif --input /backup/data.ldif
```

Run the commands as the user of the server, so that it can read the new files. The LDIF file does not hold the settings and the access rules that were changed at run time, see [Restore from LDIF](backup-restore.md#restore-from-ldif). Each server of a cluster has its own key. There, remove the server from the cluster, delete its data, and add it again with the new key.

### Security Considerations

- Store the key file on a separate, encrypted filesystem
- Never commit the key file to version control
- Back up the key file securely (without it, data is unrecoverable)
- Use environment variables for key path in containerized deployments

### Password Policy Parameters

| Parameter        | Recommended Value | Description                       |
|------------------|-------------------|-----------------------------------|
| minLength        | 12+               | Minimum password length           |
| requireUppercase | true              | At least one uppercase letter     |
| requireLowercase | true              | At least one lowercase letter     |
| requireDigit     | true              | At least one number               |
| requireSpecial   | true              | At least one special character    |
| maxAge           | 90d               | Password expiration period        |
| historyCount     | 5                 | Prevent reuse of recent passwords |

The policy holds for users. `rootDN` can set every password, and its own password in the configuration does not expire.

### Expired Passwords

A password that is older than `maxAge` no longer logs in. The LDAP answer is `invalidCredentials` with the message `the password has expired`, and the REST API answers with `password_expired`. Only a client with the right password gets this reason, and it does not count as a failed login.

- The user sets a new password with `ldappasswd` and the old password, without a login. See [Password Modify](operations.md#password-modify-rfc-3062). An administrator can also reset it.
- The age counts from the last change of the password, also when the policy was off at that time. `pwdChangedTime` of the entry shows it. A password that was set before the server kept this time does not expire until its next change.
- Open LDAP connections and REST tokens keep working until they end. A login with a certificate does not expire.

### Password History

With `historyCount: 5` a user cannot take the present password or one of the 5 before it. The server keeps the hashes of the old passwords in `pwdHistory`, which nobody can read or search. Old passwords count only from the time when the setting was on.

### Password Storage

Write a password to `userPassword` in plain text, over TLS. Oba stores its PBKDF2-SHA512 hash with 210,000 iterations and a random salt (`{PBKDF2-SHA512}210000$...`). A search, a filter or the REST API never returns or matches `userPassword`, not even for the administrator.

Existing hashes can be imported in these formats:

| Format               | Salted |
|----------------------|--------|
| `{PBKDF2-SHA512}...` | Yes    |
| `{SSHA256}base64...` | Yes    |
| `{SSHA512}base64...` | Yes    |
| `{SHA256}base64...`  | No     |
| `{SHA512}base64...`  | No     |

Oba refuses a value with any other scheme, such as `{SSHA}`, because nobody could log in with it. While the password policy is enabled, only the `rootDN` account can store a finished hash, because a hash can hide a weak password.

#### Upgrade from a version that stored plain text

Version 1.1.0 and earlier stored `userPassword` in plain text. The server does not open their data directory, so move the entries with an LDIF file:

```bash
# While the old server runs
ldapsearch -x -LLL -o ldif-wrap=no -H ldap://localhost:1389 -D "cn=admin,dc=example,dc=com" -W -b "dc=example,dc=com" "(objectClass=*)" > old.ldif

# With the new version, into a data directory without a database
oba restore -format ldif -input old.ldif -config /etc/oba/config.yaml
```

The new server stores the passwords as hashes. Users keep their passwords.

- `old.ldif`, old backups and the old data directory hold plain text passwords. Delete or protect them, and let users change their passwords if somebody else could read these files.

## Rate Limiting and Account Lockout

### Configuration

```yaml
security:
  rateLimit:
    enabled: true
    maxAttempts: 5
    lockoutDuration: 15m
```

### Behavior

- After `maxAttempts` failed authentication attempts, the account is locked
- Lockout duration is configurable via `lockoutDuration`
- Administrators can unlock an account through the REST API, or with `oba user unlock` while the server is stopped
- A lock from failed logins stops new logins only. Connections and tokens from before keep working, because everybody can cause such a lock

### Closing an Account

An administrator closes an account when they set `obaDisabled` to `TRUE`, lock it with `pwdAccountLockedTime`, rename it or delete it. This also ends the logins from before, on every server of a cluster:

- An LDAP connection of the user gets a notice of disconnection (RFC 4511, section 4.4.1) at its next operation and closes. A persistent search ends at the next change that it would show.
- The REST API answers a token of the user with `401`.

### Unlocking Accounts

Using CLI:

```bash
# Unlock a locked account
oba user unlock --dn "uid=alice,ou=users,dc=example,dc=com"
```

Using REST API:

```bash
# Unlock via REST API
curl -X POST "http://localhost:8080/api/v1/entries/uid%3Dalice%2Cou%3Dusers%2Cdc%3Dexample%2Cdc%3Dcom/unlock" \
  -H "Authorization: Bearer $TOKEN"

# Check lock status
curl "http://localhost:8080/api/v1/entries/uid%3Dalice%2Cou%3Dusers%2Cdc%3Dexample%2Cdc%3Dcom/lock-status" \
  -H "Authorization: Bearer $TOKEN"
```

Using Web UI:

1. Open **Users**
2. Search for the user and click the row. A locked user has the status **Locked**.
3. Click **Unlock account**

## Access Control Lists (ACL)

LDAP and the REST API obey the same rules:

- The first rule that matches decides. Without a match `defaultPolicy` decides, which is `deny` by default.
- The `rootDN` account always has full access, also without a rule.
- Every user who is logged in can read the schema at `cn=subschema`, without a rule. An anonymous client needs a rule with this target.
- A server without rules gives access only to `rootDN`. Set `defaultPolicy: allow` to give every client, anonymous ones included, full access.
- A search returns the entries with the `search` right and the attributes with the `read` right. A filter matches only attributes with the `search` right.
- An add needs the `add` right for the entry and for each attribute. A rename or a move needs `delete` for the old DN and `add` for the new DN, for each entry below it too.
- A `self` rule does not cover `obaDisabled` and `pwdAccountLockedTime`, unless it names them in `attributes`. A locked user could else unlock the own account.
- The REST endpoints for ACL, configuration, logs and activities are only for `rootDN`.

### ACL Configuration

```yaml
acl:
  defaultPolicy: "deny"
  rules:
    # Admin has full access
    - target: "*"
      subject: "cn=admin,dc=example,dc=com"
      rights: ["read", "write", "add", "delete", "search", "compare"]
    
    # Authenticated users can read user entries
    - target: "ou=users,dc=example,dc=com"
      subject: "authenticated"
      rights: ["read", "search"]
      attributes: ["cn", "mail", "uid", "telephoneNumber"]
    
    # Users can modify their own entry
    - target: "ou=users,dc=example,dc=com"
      subject: "self"
      rights: ["read", "write"]
      attributes: ["userPassword", "mail", "telephoneNumber"]
    
    # Anonymous can search for names only
    - target: "ou=users,dc=example,dc=com"
      subject: "anonymous"
      rights: ["search"]
      attributes: ["cn"]
```

### ACL Rights

| Right   | Description                                                |
|---------|------------------------------------------------------------|
| read    | Read entry attributes                                      |
| write   | Modify entry attributes                                    |
| add     | Create new entries                                         |
| delete  | Remove entries                                             |
| search  | Search for entries                                         |
| compare | Compare attribute values                                   |
| all     | All rights above                                           |
| proxy   | Work in the name of the target user, not included in `all` |

### Programs That Work for Their Users

A program such as an employee portal changes data for the user who sits in front of it. With the right `proxy` it logs in with its own account and sends each request in the name of that user (RFC 4370). The request then has only the rights of the user, so the portal needs neither the password of the user nor an account that may change everybody.

```yaml
- target: "ou=users,dc=example,dc=com"
  subject: "uid=portal,ou=users,dc=example,dc=com"
  rights: ["proxy"]
```

Who has the password of such an account can do everything that the users in the target can do. Keep the target small, and give the account no other rights. Nobody can work in the name of `rootDN`. The log line `work in the name of another user` names the program and the user.

### ACL Subjects

| Subject       | Description                              |
|---------------|------------------------------------------|
| anonymous     | Unauthenticated connections              |
| authenticated | Any authenticated user                   |
| self          | The entry being accessed matches bind DN |
| DN            | Specific user DN                         |
| *             | Everyone (anonymous and authenticated)   |

### ACL Hot Reload

ACL rules can be updated without server restart using external ACL file:

```yaml
# config.yaml - use external ACL file
aclFile: "/etc/oba/acl.yaml"
```

External ACL file format (`acl.yaml`):

```yaml
version: 1
defaultPolicy: "deny"
rules:
  - target: "*"
    subject: "cn=admin,dc=example,dc=com"
    scope: subtree
    rights:
      - all
  - target: "ou=users,dc=example,dc=com"
    subject: "authenticated"
    scope: subtree
    rights:
      - read
      - search
```

Hot reload methods:

```bash
# Automatic: File watcher detects changes within ~300ms

# Manual: Send SIGHUP signal
kill -SIGHUP $(cat /var/run/oba.pid)

# CLI command
oba reload acl
```

### ACL Management via REST API

Manage ACL rules through REST API (requires admin authentication):

```bash
# Get current ACL configuration
curl http://localhost:8080/api/v1/acl \
  -H "Authorization: Bearer $TOKEN"

# List all rules
curl http://localhost:8080/api/v1/acl/rules \
  -H "Authorization: Bearer $TOKEN"

# Add a new rule
curl -X POST http://localhost:8080/api/v1/acl/rules \
  -H "Authorization: Bearer $TOKEN" \
  -H "Content-Type: application/json" \
  -d '{
    "rule": {
      "target": "ou=groups,dc=example,dc=com",
      "subject": "authenticated",
      "scope": "subtree",
      "rights": ["read", "search"],
      "deny": false
    }
  }'

# Update a rule (by index)
curl -X PUT http://localhost:8080/api/v1/acl/rules/1 \
  -H "Authorization: Bearer $TOKEN" \
  -H "Content-Type: application/json" \
  -d '{
    "target": "ou=users,dc=example,dc=com",
    "subject": "authenticated",
    "scope": "subtree",
    "rights": ["read", "write", "search"]
  }'

# Delete a rule
curl -X DELETE http://localhost:8080/api/v1/acl/rules/2 \
  -H "Authorization: Bearer $TOKEN"

# Change default policy
curl -X PUT http://localhost:8080/api/v1/acl/default \
  -H "Authorization: Bearer $TOKEN" \
  -H "Content-Type: application/json" \
  -d '{"policy": "deny"}'
```

The server stores each change in its database, so the change stays active after a restart. It also writes the change to the ACL file at once. The answer has `"saved": false` when it cannot, and only the file is then behind.

See [REST API Documentation](REST_API.md#acl-management) for complete endpoint reference.

## Network Security

### Firewall Configuration

Restrict access to LDAP ports:

```bash
# Allow LDAP from internal network only
sudo ufw allow from 10.0.0.0/8 to any port 389
sudo ufw allow from 10.0.0.0/8 to any port 636

# Or using iptables
iptables -A INPUT -p tcp --dport 389 -s 10.0.0.0/8 -j ACCEPT
iptables -A INPUT -p tcp --dport 636 -s 10.0.0.0/8 -j ACCEPT
iptables -A INPUT -p tcp --dport 389 -j DROP
iptables -A INPUT -p tcp --dport 636 -j DROP
```

### Binding to Specific Interfaces

Bind to internal interfaces only:

```yaml
server:
  address: "10.0.0.1:389"
  tlsAddress: "10.0.0.1:636"
```

### Using a Reverse Proxy

For additional security, place Oba behind a reverse proxy:

```nginx
# nginx configuration
stream {
    upstream ldap_backend {
        server 127.0.0.1:389;
    }
    
    server {
        listen 389;
        proxy_pass ldap_backend;
        proxy_timeout 30s;
    }
}
```

## Secure Deployment Checklist

### Pre-Deployment

- [ ] Generate or obtain TLS certificates
- [ ] Configure strong password policy
- [ ] Set up ACL rules following least privilege principle
- [ ] Configure rate limiting
- [ ] Set secure file permissions

### File Permissions

```bash
# Configuration file
chmod 600 /etc/oba/config.yaml
chown oba:oba /etc/oba/config.yaml

# TLS certificates
chmod 600 /etc/oba/certs/server.key
chmod 644 /etc/oba/certs/server.crt
chown oba:oba /etc/oba/certs/*

# Data directory
chmod 700 /var/lib/oba
chown oba:oba /var/lib/oba
```

### Post-Deployment

- [ ] Verify TLS is working correctly
- [ ] Test ACL rules
- [ ] Verify password policy enforcement
- [ ] Set up monitoring and alerting
- [ ] Configure log rotation
- [ ] Document emergency procedures

## Security Monitoring

### Audit Logging

Oba provides comprehensive audit logging for all operations, which is essential for security monitoring and compliance requirements.

#### Configuration

Enable detailed logging for security events:

```yaml
logging:
  level: "info"
  format: "json"
  output: "/var/log/oba/oba.log"
  store:
    enabled: true
    dbPath: "/var/lib/oba/log"
    maxEntries: 100000
    archiveDir: "/var/lib/oba/log/archive"
```

#### Logged Operations

All LDAP and REST API operations are logged with detailed context:

| Operation      | Logged Details                                  |
|----------------|-------------------------------------------------|
| Bind (Login)   | User DN, client IP, success/failure             |
| Search         | Base DN, filter, scope, result count, client IP |
| Add            | Entry DN, client IP                             |
| Modify         | Entry DN, modified attributes, client IP        |
| Delete         | Entry DN, client IP                             |
| ModifyDN       | Old DN, new DN, client IP                       |
| Compare        | Entry DN, attribute, client IP                  |
| Disable/Enable | Entry DN, action, client IP                     |
| ACL Changes    | Rule details, action (add/update/delete)        |
| Config Changes | Section modified, new values                    |

#### Log Entry Format

Each audit log entry includes:

```json
{
  "timestamp": "2026-02-21T10:30:00Z",
  "level": "info",
  "source": "rest",
  "user": "cn=admin,dc=example,dc=com",
  "message": "search completed",
  "remoteAddr": "192.168.1.100",
  "baseDN": "ou=users,dc=example,dc=com",
  "filter": "(objectClass=person)",
  "scope": "sub",
  "results": 25
}
```

#### Querying Audit Logs

When persistent log storage is enabled, logs can be queried via REST API:

```bash
# Query recent logs
curl "http://localhost:8080/api/v1/logs?limit=100" \
  -H "Authorization: Bearer $TOKEN"

# Filter by user
curl "http://localhost:8080/api/v1/logs?user=admin" \
  -H "Authorization: Bearer $TOKEN"

# Filter by source (ldap or rest)
curl "http://localhost:8080/api/v1/logs?source=ldap" \
  -H "Authorization: Bearer $TOKEN"

# Export for compliance
curl "http://localhost:8080/api/v1/logs/export?format=csv" \
  -H "Authorization: Bearer $TOKEN" -o audit.csv
```

See [REST API Documentation](REST_API.md#log-management) for complete log query options.

### Log Events to Monitor

| Event Type            | Log Level | Action                          |
|-----------------------|-----------|---------------------------------|
| Failed authentication | warn      | Monitor for brute force attacks |
| Account lockout       | warn      | Investigate potential attacks   |
| ACL denial            | info      | Review access patterns          |
| Configuration change  | info      | Audit trail                     |
| TLS handshake failure | warn      | Check client compatibility      |

### Log Analysis

```bash
# Find failed authentication attempts
grep "bind failed" /var/log/oba/oba.log | jq '.'

# Count failed attempts by IP
grep "bind failed" /var/log/oba/oba.log | jq -r '.client' | sort | uniq -c | sort -rn

# Find account lockouts
grep "account locked" /var/log/oba/oba.log
```

## Incident Response

### Suspected Breach

1. Isolate the server from the network
2. Preserve logs and evidence
3. Analyze access patterns
4. Reset compromised credentials
5. Review and update ACL rules
6. Restore from known-good backup if necessary

### Account Compromise

```bash
# Lock the compromised account immediately
oba user lock --dn "uid=compromised,ou=users,dc=example,dc=com"

# Review recent activity in logs
grep "uid=compromised" /var/log/oba/oba.log

# Reset password after investigation
oba user passwd --dn "uid=compromised,ou=users,dc=example,dc=com"

# Unlock when ready
oba user unlock --dn "uid=compromised,ou=users,dc=example,dc=com"
```

## Compliance Considerations

### Data Protection

- Encrypt data at rest (use encrypted filesystem)
- Encrypt data in transit (TLS)
- Implement access controls (ACL)
- Maintain audit logs

### Password Requirements

Common compliance frameworks require:

| Framework | Min Length | Complexity | Expiration |
|-----------|------------|------------|------------|
| PCI DSS   | 7          | Yes        | 90 days    |
| HIPAA     | 8          | Yes        | Varies     |
| SOC 2     | 8          | Yes        | 90 days    |
| NIST      | 8          | No         | No         |

Configure password policy according to your compliance requirements.
