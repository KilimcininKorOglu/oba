# Cluster Mode (High Availability)

Several Oba servers can hold the same directory. When one of them stops, the others continue. Every server takes logins, searches and changes.

This guide tells how to set up and operate a cluster. [Cluster Design](cluster-design.md) tells how it works inside.

## What a Cluster Guarantees

- With three servers, one can stop. With five servers, two can stop. A change needs the majority of the servers.
- A change that got a success answer is on the disks of the majority. It is not lost when a server fails.
- A change works on every server. The server sends it to the leader and answers when it has the change itself.
- Without a majority, each server still answers searches and logins, but refuses changes with `unavailable` (LDAP 52, HTTP 503).
- The other servers show a change after about one heartbeat (100 ms). A client that must read its own change at once stays on one server.

| Data                                           | Same on all servers                                                         |
|------------------------------------------------|-----------------------------------------------------------------------------|
| Entries and passwords                          | Yes                                                                         |
| Failed logins and account locks                | Yes                                                                         |
| Settings that the API can change, access rules | Yes                                                                         |
| Key of the REST tokens                         | Yes, unless `rest.jwtSecret` is set. Then set the same value on all servers |
| Server logs                                    | No. Each server keeps its own, and the API shows all of them                |
| Addresses, certificates, root password         | No. They come from the configuration file of each server                    |

## Quick Start with Docker

```bash
make up-cluster          # Build and start three servers, HAProxy and the web panel
make verify-cluster      # Check the cluster, also with killed servers and a cut network
make logs-cluster        # Follow the output
make down-cluster        # Stop everything
make clean-cluster-data  # Delete the data and logs of the stopped cluster
```

The service `certs` creates the certificate authority at the first start and new server certificates at each start. The files are in `docker-cluster/ca` and `docker-cluster/node*/certs`. Git ignores them.

| Service              | URL                                       |
|----------------------|-------------------------------------------|
| LDAP (load balanced) | `ldap://localhost:389`                    |
| REST (load balanced) | `http://localhost:8080`                   |
| Web panel            | `http://localhost:3000`                   |
| HAProxy statistics   | `http://localhost:8404/stats`             |
| LDAP of each server  | `ldap://localhost:1389`, `:2389`, `:3389` |
| REST of each server  | `http://localhost:8081`, `:8082`, `:8083` |

## Set Up a Cluster

### 1. Create the certificates

The servers accept only each other. Each server proves with a certificate that it belongs to the cluster, and the certificate names its ID.

```bash
# Once, on a computer that you trust
oba cluster init-ca -out ./ca

# Once for each server
oba cluster issue-cert -ca ./ca -node 1 -out ./node1
oba cluster issue-cert -ca ./ca -node 2 -out ./node2
oba cluster issue-cert -ca ./ca -node 3 -out ./node3
```

Copy `ca.crt`, `node-N.crt` and `node-N.key` to server N. Keep `ca.key` away from the servers: whoever has it can add a server to the cluster.

### 2. Configure each server

```yaml
cluster:
  enabled: true
  listen: ":4445"
  caCert: "/etc/oba/certs/ca.crt"
  cert: "/etc/oba/certs/node-1.crt"
  key: "/etc/oba/certs/node-1.key"
  peers:
    - id: 1
      addr: "node1.example.com:4445"
    - id: 2
      addr: "node2.example.com:4445"
    - id: 3
      addr: "node3.example.com:4445"
```

Only `cert` and `key` differ between the servers. `peers` names the first members and counts only at the very first start. See the [Configuration Reference](configuration.md#cluster-configuration) for all parameters.

### 3. Start the servers

Start all three with empty data directories. They elect a leader within a few seconds. Each server then answers with `"ready": true`:

```bash
curl http://node1.example.com:8080/api/v1/cluster/ready
```

### 4. Put a load balancer in front

Send traffic to every server that answers `GET /api/v1/cluster/ready` with 200. A server answers 503 while it has no contact with the majority or does not have the present data. `docker-cluster/haproxy.cfg` is a complete example.

LDAP clients keep connections open and idle, and a persistent search waits for the next change. Give the load balancer a long idle timeout for LDAP and TCP keep-alive probes on both sides. The example uses 24 hours.

## Members

Send these requests as the administrator to any member. They need a token:

```bash
TOKEN=$(curl -s http://node1.example.com:8080/api/v1/auth/bind \
  -H "Content-Type: application/json" \
  -d '{"dn":"cn=admin,dc=example,dc=com","password":"admin"}' | jq -r .token)
```

### Add a server

1. Issue a certificate with a new ID.
2. Configure the new server with `join: true`, its own `address` and no `peers`, and start it with an empty data directory. It waits.
3. Add it:

```bash
curl -X PUT http://node1.example.com:8080/api/v1/cluster/members/4 \
  -H "Authorization: Bearer $TOKEN" -H "Content-Type: application/json" \
  -d '{"address": "node4.example.com:4445"}'
```

The server gets the data first. It gets its vote when it has caught up. Use an odd number of servers, because a fourth server does not let one more server fail.

### Remove a server

```bash
curl -X DELETE http://node1.example.com:8080/api/v1/cluster/members/4 -H "Authorization: Bearer $TOKEN"
```

Then stop the server. The others refuse it from now on.

### Replace a server that lost its data

A server that comes back with an empty disk has lost what it confirmed, so the others refuse it. Remove it, configure it with `join: true` and an empty data directory, start it and add it again. The ID can stay the same.

### Change an address

Change `cluster.address` in the configuration of the server and restart it. It tells the others its new address.

### Make a cluster from a single server

A single server has the ID 1, or its old ID if it is the last one of a former cluster. Give it a certificate for this ID (`oba cluster issue-cert -node 1`), set `cluster.enabled` and `cluster.address`, leave `peers` empty and restart it. It keeps its data. Then add the other servers as described above.

## Certificates

| Certificate | Valid for | Renew                                                               |
|-------------|-----------|---------------------------------------------------------------------|
| Server      | 825 days  | `oba cluster issue-cert` into the same directory. No restart        |
| Authority   | 3650 days | A new authority needs new certificates on all servers and a restart |

The option `-days` sets another validity. A server with an expired certificate loses its contact to the others, so watch the date:

```bash
openssl x509 -enddate -noout -in /etc/oba/certs/node-1.crt
```

If a server key was stolen, remove the server from the cluster and add it again with another ID.

## Settings and Access Rules

A change through the REST API or the web panel applies to all servers and survives restarts. The configuration files give only the first values: after the first change through the API, an edit of `config.yaml` or `acl.yaml` has no effect on that setting or on the rules while the cluster has more than one member.

## Server Logs

Each server writes to its own log database, with its own `maxEntries` and `archiveDir`. The log API and the web panel ask all servers and show the lines in the order of their time. Each line names its server. When a server does not answer, the result names it, and its lines are back as soon as the server is.

## Monitoring

| Endpoint                     | Meaning                                                               |
|------------------------------|-----------------------------------------------------------------------|
| `GET /api/v1/cluster/health` | 200 while the process runs. Use it to decide on a restart             |
| `GET /api/v1/cluster/ready`  | 200 while the server can take traffic. Use it in the load balancer    |
| `GET /api/v1/cluster/status` | Role, leader, members, and how far the server has applied the changes |

Set an alert on a server that is not ready for longer than a minute, and on the free disk space. A server that cannot write its disk ends its process, because it must not stay in service with old answers.

## Backup and Disaster

Back up one server with `oba backup`. The server can run meanwhile, and the backup has every change that it confirmed before. After a power failure, start the server once before you back up its data. A cluster does not replace a backup, because it repeats a wrong deletion on all servers.

If the majority of the servers is lost for good, or to go back to a backup:

1. Stop all servers.
2. Restore the backup on one server with `oba restore` and start it. It is now a single server.
3. Empty the data directories of the others, set `join: true`, start them and add them one by one.

## Troubleshooting

| Symptom                                             | Cause and solution                                                                                                |
|-----------------------------------------------------|-------------------------------------------------------------------------------------------------------------------|
| Changes answer `unavailable`                        | Fewer than the majority of the servers run or reach each other. Check `/cluster/status` on each one               |
| A change answers that the result is not known       | The leader failed while it worked on it. Read the entry to see if the change is there, and repeat it if it is not |
| A server is never ready                             | It cannot reach the others on the cluster port, or they refuse it. Its log names the reason                       |
| The log names a certificate error                   | The certificate is expired, comes from another authority, or names another ID than the member list                |
| The server does not start and names `cluster.peers` | The ID in its certificate is not in `peers`                                                                       |
| A new server waits forever                          | Nobody has added it yet, or its data directory was not empty                                                      |
