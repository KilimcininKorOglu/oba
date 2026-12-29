# Oba

Oba is an LDAP v3 directory server in pure Go. It uses only the Go standard library and stores its data in ObaDB, an embedded database engine made for LDAP. It runs as a single server or as a cluster, and comes with a REST API and a web admin panel.

Current Version: 1.1.0

## Features

**LDAP**

- All LDAP v3 operations, LDAPS and StartTLS
- Login with a password, with a client certificate (SASL EXTERNAL) or with SASL PLAIN over TLS
- Paged and sorted results, transactions, assertions, and reads before and after a change
- Change streams with Persistent Search and Content Synchronization (RFC 4533)
- Every entry is checked against the schema of the LDAP RFCs. You can add your own attributes while the server runs

**Security**

- Access control rules for entries and single attributes
- Password policy with expiration and history
- Account lockout after failed logins
- Encryption at rest (AES-256-GCM)
- A login with a password needs TLS, unless you turn this off

**Operation**

- Cluster with Raft consensus and mutual TLS. Every server takes reads and writes, and members join and leave while the cluster runs
- Access rules, schema, certificates and most settings change without a restart
- Crash recovery with a write-ahead log
- Backup and restore, also as LDIF
- Log storage with search, export and archives

## Quick Start

### Docker

You need Docker with Compose and `make`.

```bash
git clone https://github.com/KilimcininKorOglu/oba.git
cd oba

make up           # One server
make up-cluster   # Or three servers behind a load balancer
```

The two setups use the same ports, so run only one of them at a time.

| Service   | One server              | Cluster                 |
|-----------|-------------------------|-------------------------|
| LDAP      | `ldap://localhost:1389` | `ldap://localhost:389`  |
| REST API  | `http://localhost:8080` | `http://localhost:8080` |
| Web panel | `http://localhost:3000` | `http://localhost:3000` |

Log in to the panel with the user `admin` and the password `admin`, or search with an LDAP client:

```bash
ldapsearch -x -H ldap://localhost:1389 -D "cn=admin,dc=example,dc=com" -w admin -b "dc=example,dc=com" "(objectClass=*)"
```

These setups are for tests. They have a known password and accept logins without TLS. See the [Security Guide](docs/security.md) before you use Oba in production.

### From Source

You need Go 1.27.5 or later and `make`. On Windows, run `make` in WSL or Git Bash, because the targets need a Unix shell.

```bash
git clone https://github.com/KilimcininKorOglu/oba.git
cd oba
make build
```

Save this as `config.yaml`:

```yaml
server:
  address: ":1389"

directory:
  baseDN: "dc=example,dc=com"
  rootDN: "cn=admin,dc=example,dc=com"
  rootPassword: "admin"

storage:
  dataDir: "./data"

security:
  # Only for a local test: passwords travel without TLS
  allowPlaintextBind: true

rest:
  enabled: true
  address: ":8080"
```

Then start the server:

```bash
./bin/oba_$(go env GOOS)_$(go env GOARCH) serve --config config.yaml
```

### Example Data

The [example company](examples/company/README.md) has users, groups, service accounts and access rules. Load it into a running server with `scripts/company.sh load`. The script needs the OpenLDAP client tools.

## Configuration

- `config.example.yaml` shows every setting. The [Configuration Reference](docs/configuration.md) explains them.
- `acl.example.yaml` shows the access rules. Name your file in `aclFile`. Without rules, only the administrator (`rootDN`) has access.
- `schema.example.ldif` shows how to define your own attributes. Add them in the web panel (**Schema**), with the REST API or with a file. See [Schema](docs/configuration.md#schema).

## Commands

```
oba serve       Start the LDAP server
oba backup      Create a backup
oba restore     Restore a backup
oba user        Manage users (add, delete, passwd, list, lock, unlock)
oba config      Manage the configuration (validate, init, show)
oba cluster     Create the certificates of a cluster (init-ca, issue-cert)
oba reload      Reload the access rules (acl)
oba version     Show the version
```

`oba <command> -h` shows the options of a command.

## LDAP Support

| Operation           | Notes                                              |
|---------------------|----------------------------------------------------|
| Bind, Unbind        | Simple, SASL EXTERNAL and SASL PLAIN               |
| Search, Compare     | With aliases, referrals and language tags          |
| Add, Delete, Modify | Modify also with increment (RFC 4525)              |
| ModifyDN            | Renames or moves an entry with everything below it |
| Abandon, Cancel     | RFC 4511 and RFC 3909                              |
| StartTLS            | RFC 4511                                           |
| Password Modify     | RFC 3062, only over TLS                            |
| Who am I?           | RFC 4532                                           |
| Transactions        | RFC 5805                                           |

| Control                 | Standard                       |
|-------------------------|--------------------------------|
| Paged results           | RFC 2696                       |
| Server-side sorting     | RFC 2891                       |
| Content synchronization | RFC 4533                       |
| Persistent search       | draft-ietf-ldapext-psearch     |
| Assertion               | RFC 4528                       |
| Pre-read and post-read  | RFC 4527                       |
| Proxied authorization   | RFC 4370, needs an access rule |
| ManageDsaIT             | RFC 3296                       |

## Web Admin Panel

- Dashboard with server, storage, security and cluster state
- Users and groups: add, edit and move, and disable or unlock a user
- Organization chart: everybody who has a manager (`manager`) or is one. A group with the box **This group is a department** (`businessCategory: department`) is in the list of departments, and a user who gets this department becomes a member of the group
- Browse, search, compare and edit all entries, also many at once
- Access rules, schema and settings
- Logs of all servers, with filters and export

## Architecture

An LDAP or REST request goes through these layers. Every change goes through the replicated log, also on a single server.

| Layer           | Location                                 | Role                                                |
|-----------------|------------------------------------------|-----------------------------------------------------|
| LDAP and REST   | `internal/server`, `internal/rest`       | Connections, requests and answers                   |
| Backend         | `internal/backend`                       | Access rules, schema and password policy            |
| Replication     | `internal/replica`, `internal/consensus` | Order of all changes, the only writer of the data   |
| Storage (ObaDB) | `internal/storage`                       | Transactions, snapshots, indexes and crash recovery |

The design documents describe the [cluster](docs/cluster-design.md) and the [LDAP server](docs/ldap-design.md).

## Documentation

- [Getting Started](docs/getting-started.md)
- [Installation Guide](docs/installation.md)
- [Configuration Reference](docs/configuration.md)
- [Security Guide](docs/security.md)
- [Cluster Mode](docs/cluster.md)
- [Operations Guide](docs/operations.md)
- [Backup and Restore](docs/backup-restore.md)
- [REST API Reference](docs/REST_API.md)
- [Change Streams](docs/change-streams.md)
- [Troubleshooting](docs/troubleshooting.md)

## Development

```bash
make test             # Run all tests
make test-race        # Run all tests with the race detector
make lint             # Run fmt, vet and golangci-lint
make verify-cluster   # Check a running cluster with killed servers and a cut network
make help             # Show every target
```

The web panel is in `web/` and needs Node.js 20 or later: `npm install`, then `npm run dev`.

## License

[MIT License](LICENSE)
