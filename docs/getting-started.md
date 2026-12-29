# Getting Started with Oba

Oba is a lightweight, zero-dependency LDAP server implementation written in pure Go. This guide will help you get up and running quickly.

## Prerequisites

- Go 1.27.5 or later (for building from source)
- A Unix-like operating system (Linux, macOS) or Windows
- Docker (optional, for containerized deployment)

## Quick Start

### Option 1: Using Docker (Recommended)

The fastest way to get started:

```bash
# Clone the repository
git clone https://github.com/KilimcininKorOglu/oba.git
cd oba

# Start with Docker Compose
docker compose up -d

# Test the connection
ldapsearch -x -H ldap://localhost:1389 -D "cn=admin,dc=example,dc=com" -w admin -b "dc=example,dc=com" "(objectClass=*)"
```

Services available:
- LDAP Server: `ldap://localhost:1389`
- REST API: `http://localhost:8080`
- Web Admin Panel: `http://localhost:3000`

Default credentials:
- DN: `cn=admin,dc=example,dc=com`
- Password: `admin`

### Option 2: Build from Source

```bash
# Clone the repository
git clone https://github.com/KilimcininKorOglu/oba.git
cd oba

# Build using Makefile
make build

# Or build directly with Go
go build -o bin/oba ./cmd/oba
```

### 2. Create Configuration File

```bash
# Copy the example configuration
cp config.example.yaml config.yaml

# Edit the configuration
# Set your directory configuration (baseDN, rootDN, rootPassword)
```

Example `config.yaml`:

```yaml
server:
  address: ":1389"

directory:
  baseDN: "dc=example,dc=com"
  rootDN: "cn=admin,dc=example,dc=com"
  rootPassword: "your-secure-password"

storage:
  dataDir: "/var/lib/oba"  # Absolute or relative path
  pageSize: 4096

security:
  # Only for this first test: accept passwords without TLS. In production set
  # server.tlsCert and server.tlsKey instead, see the Security Guide.
  allowPlaintextBind: true

logging:
  level: "info"
  format: "json"
  output: "stdout"
```

### 3. Start the Server

```bash
./bin/oba serve --config config.yaml
```

**Note:** Port 389 requires root privileges. Use a higher port like 1389 for non-root users, or run with sudo.

### 4. Test the Connection

```bash
# Search as the administrator. Other users and anonymous clients find entries only
# when an ACL rule allows it, see the Security Guide.
ldapsearch -x -H ldap://localhost:1389 \
  -D "cn=admin,dc=example,dc=com" -w your-secure-password \
  -b "dc=example,dc=com" "(objectClass=*)"
```

## Adding Your First Entries

Create the base structure:

```bash
ldapadd -x -H ldap://localhost:1389 -D "cn=admin,dc=example,dc=com" -w your-secure-password << 'EOF'
dn: dc=example,dc=com
objectClass: top
objectClass: domain
dc: example

dn: ou=users,dc=example,dc=com
objectClass: top
objectClass: organizationalUnit
ou: users

dn: ou=groups,dc=example,dc=com
objectClass: top
objectClass: organizationalUnit
ou: groups

dn: uid=alice,ou=users,dc=example,dc=com
objectClass: top
objectClass: person
objectClass: inetOrgPerson
uid: alice
cn: Alice Smith
sn: Smith
mail: alice@example.com
userPassword: secret123
EOF
```

## Makefile Commands

| Command               | Description                      |
|-----------------------|----------------------------------|
| `make build`          | Build the binary to bin/         |
| `make test`           | Run all tests                    |
| `make test-race`      | Run tests with race detector     |
| `make test-cover`     | Run tests with coverage          |
| `make bench`          | Run benchmarks                   |
| `make clean`          | Remove build artifacts           |
| `make run`            | Build and run the server         |
| `make up`             | Build and start all services     |
| `make down`           | Stop all services                |
| `make up-cluster`     | Build and start cluster services |
| `make down-cluster`   | Stop cluster services            |
| `make verify-cluster` | Run cluster verification script  |

## CLI Commands

| Command          | Description                |
|------------------|----------------------------|
| `oba serve`      | Start the LDAP server      |
| `oba backup`     | Create database backup     |
| `oba restore`    | Restore from backup        |
| `oba user`       | User management            |
| `oba config`     | Configuration management   |
| `oba reload acl` | Reload ACL without restart |
| `oba version`    | Show version information   |

## Directory Structure

After installation, Oba uses the following directory structure:

| Path             | Description                    |
|------------------|--------------------------------|
| /var/lib/oba     | Default data directory         |
| /var/lib/oba/wal | Write-ahead log files          |
| /etc/oba         | Configuration files (optional) |
| /var/log/oba     | Log files (if file logging)    |

## Next Steps

- [Installation Guide](installation.md) - Detailed installation instructions
- [Configuration Reference](configuration.md) - Complete configuration options
- [REST API Documentation](REST_API.md) - HTTP/JSON API reference
- [Security Guide](security.md) - Security best practices
- [Operations Guide](operations.md) - Day-to-day operations
