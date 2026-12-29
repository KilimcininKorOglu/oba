# Oba REST API Documentation

This document provides comprehensive documentation for the Oba LDAP Server REST API. The REST API provides a JSON-based HTTP interface to perform LDAP operations, making it easier to integrate with web applications and services that don't have native LDAP support.

## Table of Contents

1. [Overview](#overview)
2. [Configuration](#configuration)
3. [Authentication](#authentication)
4. [Endpoints](#endpoints)
   - [Health Check](#health-check)
   - [Server Statistics](#server-statistics)
   - [Recent Activities](#recent-activities)
   - [Bind (Authentication)](#bind-authentication)
   - [Get the Session Owner](#get-the-session-owner)
   - [Get Entry](#get-entry)
   - [Search](#search)
   - [Streaming Search](#streaming-search)
   - [Add Entry](#add-entry)
   - [Modify Entry](#modify-entry)
   - [Delete Entry](#delete-entry)
   - [Modify DN (Move/Rename)](#modify-dn-moverename)
   - [Disable Entry](#disable-entry)
   - [Enable Entry](#enable-entry)
   - [Unlock Account](#unlock-account)
   - [Get Lock Status](#get-lock-status)
   - [Get the Lock Status of Many Accounts](#get-the-lock-status-of-many-accounts)
   - [Compare](#compare)
   - [Bulk Operations](#bulk-operations)
   - [ACL Management](#acl-management)
   - [Schema Management](#schema-management)
   - [Config Management](#config-management)
   - [Log Management](#log-management)
   - [Cluster Management](#cluster-management)
5. [Error Handling](#error-handling)
6. [Rate Limiting](#rate-limiting)
7. [CORS Configuration](#cors-configuration)
8. [TLS/HTTPS Support](#tlshttps-support)

---

## Overview

The REST API runs as an optional HTTP server alongside the main LDAP server. It provides:

- JSON request/response format
- JWT and HTTP Basic authentication
- RESTful endpoints for all LDAP operations
- Pagination support for search results
- Streaming search with NDJSON format
- Bulk operations for batch processing
- Rate limiting per IP address
- CORS support for browser-based applications

### Base URL

All API endpoints are prefixed with `/api/v1/`. For example:

```
http://localhost:8080/api/v1/health
http://localhost:8080/api/v1/search
```

### Content Type

All requests and responses use JSON format:

```
Content-Type: application/json
```

Exception: Streaming search uses NDJSON (Newline Delimited JSON):

```
Content-Type: application/x-ndjson
```

### Request Body

A body is one JSON value in UTF-8. The server refuses a body with `invalid_request` when it has other bytes, half of a surrogate pair such as `\ud800`, two members with the same name or data after the value. It never stores a changed form of such a body.

### Request Size

A body can have 96 MB, which is enough for the largest entry (64 MB) in Base64 form. A login can have 64 KB. A larger body gives `413` with `request_too_large`. Split a larger bulk request into parts.

### Methods

- HEAD works on every GET endpoint. It gives the same status and headers without the content.
- A method that the path does not have gives `405 Method Not Allowed`. The `Allow` header lists the methods of the path.
- A method that no endpoint has gives `501 Not Implemented`.
- Every answer has `Cache-Control: no-store`, because it holds directory data or a token.

---

## Configuration

Enable and configure the REST API in your `config.yaml`:

```yaml
rest:
  # Enable REST API
  enabled: true
  
  # HTTP listen address
  address: ":8080"
  
  # HTTPS listen address (optional, uses server.tlsCert and server.tlsKey)
  tlsAddress: ":8443"
  
  # Key that signs the tokens (optional). Without it the server creates a random
  # key that all servers of a cluster share.
  # Generate with: openssl rand -hex 32
  jwtSecret: "your-secret-key-at-least-32-characters-long"
  
  # Token TTL (time-to-live)
  tokenTTL: 24h
  
  # Rate limit (requests per second per IP, 0 = disabled)
  rateLimit: 100
  
  # CORS allowed origins
  corsOrigins:
    - "*"
```

### Configuration Options

| Option        | Type     | Default | Description                                                      |
|---------------|----------|---------|------------------------------------------------------------------|
| `enabled`     | bool     | `false` | Enable or disable the REST API                                   |
| `address`     | string   | `:8080` | HTTP listen address                                              |
| `tlsAddress`  | string   | `""`    | HTTPS listen address (empty to disable)                          |
| `jwtSecret`   | string   | `""`    | Key that signs the tokens, at least 32 bytes (empty: random key) |
| `tokenTTL`    | duration | `24h`   | JWT token validity period                                        |
| `rateLimit`   | int      | `100`   | Max requests per second per IP (0 = disabled)                    |
| `corsOrigins` | []string | `["*"]` | Allowed CORS origins                                             |

---

## Authentication

The REST API supports two authentication methods:

### 1. JWT Bearer Token (Recommended)

First, obtain a token by authenticating with the bind endpoint:

```bash
curl -X POST http://localhost:8080/api/v1/auth/bind \
  -H "Content-Type: application/json" \
  -d '{"dn": "cn=admin,dc=example,dc=com", "password": "admin"}'
```

Response:

```json
{
  "success": true,
  "token": "eyJhbGciOiJIUzI1NiIsInR5cCI6IkpXVCJ9..."
}
```

Then use the token in subsequent requests:

```bash
curl http://localhost:8080/api/v1/search?baseDN=dc=example,dc=com \
  -H "Authorization: Bearer eyJhbGciOiJIUzI1NiIsInR5cCI6IkpXVCJ9..."
```

#### JWT Token Structure

The JWT token contains the following claims:

| Claim | Description                          |
|-------|--------------------------------------|
| `dn`  | Distinguished Name of the bound user |
| `iat` | Issued At timestamp (Unix)           |
| `exp` | Expiration timestamp (Unix)          |

### 2. HTTP Basic Authentication

You can also use HTTP Basic Auth for each request:

```bash
curl http://localhost:8080/api/v1/search?baseDN=dc=example,dc=com \
  -u "cn=admin,dc=example,dc=com:admin"
```

Or with explicit header:

```bash
curl http://localhost:8080/api/v1/search?baseDN=dc=example,dc=com \
  -H "Authorization: Basic Y249YWRtaW4sZGM9ZXhhbXBsZSxkYz1jb206YWRtaW4="
```

### Refused Requests

A request without a valid login gives `401 Unauthorized` with the header `WWW-Authenticate: Bearer realm="oba"`. For a token that is wrong or expired, or whose account is closed, the header also has `error="invalid_token"`: get a new token. The header does not offer Basic, because a browser would then show its own login window. Basic authentication works without that offer.

A `503` means that the server cannot check the login now. The token can still be good, so keep it and try again.

### Public Endpoints (No Authentication Required)

The following endpoints do not require authentication:

- `GET /api/v1/health` - Health check
- `POST /api/v1/auth/bind` - Authentication
- `GET /api/v1/config/public` - Public configuration (baseDN)

---

## Endpoints

### Health Check

Check the server status and get runtime statistics.

#### Request

```
GET /api/v1/health
```

No authentication required.

#### Response

```json
{
  "status": "ok",
  "version": "1.0.0",
  "uptime": "2h30m15s",
  "uptimeSecs": 9015,
  "startTime": "2024-01-15T10:30:00Z",
  "connections": 5,
  "requests": 1234
}
```

#### Response Fields

| Field         | Type   | Description                  |
|---------------|--------|------------------------------|
| `status`      | string | Server status (`ok`)         |
| `version`     | string | API version                  |
| `uptime`      | string | Human-readable uptime        |
| `uptimeSecs`  | int    | Uptime in seconds            |
| `startTime`   | string | Server start time (ISO 8601) |
| `connections` | int    | Current active connections   |
| `requests`    | int    | Total requests processed     |

#### Example

```bash
curl http://localhost:8080/api/v1/health
```

---

### Server Statistics

Get comprehensive server statistics including storage, security, system, and operation metrics.

#### Request

```
GET /api/v1/stats
```

Requires authentication.

#### Response

```json
{
  "status": "ok",
  "version": "1.0.1",
  "uptime": "2h30m15s",
  "uptimeSecs": 9015,
  "startTime": "2024-01-15T10:30:00Z",
  "connections": 5,
  "requests": 1234,
  "timezone": "Europe/Istanbul",
  "storage": {
    "entryCount": 150,
    "indexCount": 5,
    "totalPages": 1024,
    "usedPages": 256,
    "freePages": 768,
    "bufferPoolSize": 128,
    "dirtyPages": 4,
    "activeTransactions": 1,
    "walSize": 4096,
    "databaseSizeBytes": 4194304
  },
  "security": {
    "lockedAccounts": 0,
    "disabledAccounts": 2,
    "failedLogins24h": 5
  },
  "system": {
    "goRoutines": 15,
    "memoryAlloc": 8388608,
    "memoryTotal": 16777216,
    "memorySys": 20971520,
    "numGC": 10,
    "numCPU": 4
  },
  "operations": {
    "binds": 100,
    "searches": 500,
    "adds": 25,
    "modifies": 50,
    "deletes": 10,
    "compares": 5
  }
}
```

#### Response Fields

| Field                        | Type   | Description                            |
|------------------------------|--------|----------------------------------------|
| `status`                     | string | Server status                          |
| `version`                    | string | Server version                         |
| `uptime`                     | string | Human-readable uptime                  |
| `uptimeSecs`                 | int    | Uptime in seconds                      |
| `startTime`                  | string | Server start time (ISO 8601)           |
| `connections`                | int    | Current active connections             |
| `requests`                   | int    | Total requests processed               |
| `timezone`                   | string | Server timezone                        |
| `storage.entryCount`         | int    | Total LDAP entries                     |
| `storage.indexCount`         | int    | Number of indexes                      |
| `storage.totalPages`         | int    | Total database pages                   |
| `storage.usedPages`          | int    | Used database pages                    |
| `storage.freePages`          | int    | Free database pages                    |
| `storage.bufferPoolSize`     | int    | Buffer pool size (pages)               |
| `storage.dirtyPages`         | int    | Dirty pages in buffer                  |
| `storage.activeTransactions` | int    | Active transactions                    |
| `security.lockedAccounts`    | int    | Accounts locked due to failed logins   |
| `security.disabledAccounts`  | int    | Manually disabled accounts             |
| `security.failedLogins24h`   | int    | Failed login attempts in last 24 hours |
| `system.goRoutines`          | int    | Active goroutines                      |
| `system.memoryAlloc`         | int    | Allocated memory (bytes)               |
| `system.memorySys`           | int    | System memory (bytes)                  |
| `system.numGC`               | int    | Garbage collection cycles              |
| `system.numCPU`              | int    | Number of CPUs                         |
| `operations.binds`           | int    | Total bind operations                  |
| `operations.searches`        | int    | Total search operations                |
| `operations.adds`            | int    | Total add operations                   |
| `operations.modifies`        | int    | Total modify operations                |
| `operations.deletes`         | int    | Total delete operations                |
| `operations.compares`        | int    | Total compare operations               |

#### Example

```bash
curl -H "Authorization: Bearer $TOKEN" http://localhost:8080/api/v1/stats
```

---

### Recent Activities

Get recent activity log entries.

#### Request

```
GET /api/v1/activities
```

Requires admin authentication (rootDN).

#### Query Parameters

| Parameter | Type | Default | Description                 |
|-----------|------|---------|-----------------------------|
| `limit`   | int  | 10      | Number of entries (max 100) |

#### Response

```json
{
  "activities": [
    {
      "timestamp": "2024-01-15T12:30:00Z",
      "type": "info",
      "user": "cn=admin,dc=example,dc=com",
      "message": "login successful",
      "source": "rest"
    },
    {
      "timestamp": "2024-01-15T12:29:00Z",
      "type": "info",
      "user": "uid=john,ou=users,dc=example,dc=com",
      "message": "entry modified",
      "source": "rest"
    }
  ],
  "count": 2
}
```

#### Response Fields

| Field                    | Type   | Description                   |
|--------------------------|--------|-------------------------------|
| `activities`             | array  | List of activity entries      |
| `activities[].timestamp` | string | Activity timestamp (ISO 8601) |
| `activities[].type`      | string | Log level (info, warn, error) |
| `activities[].user`      | string | User DN who performed action  |
| `activities[].message`   | string | Activity description          |
| `activities[].source`    | string | Source (rest, ldap, system)   |
| `count`                  | int    | Number of returned activities |

#### Example

```bash
curl -H "Authorization: Bearer $TOKEN" "http://localhost:8080/api/v1/activities?limit=20"
```

---

### Bind (Authentication)

Authenticate with LDAP credentials and obtain a JWT token.

#### Request

```
POST /api/v1/auth/bind
```

No authentication required.

#### Request Body

```json
{
  "dn": "cn=admin,dc=example,dc=com",
  "password": "admin"
}
```

| Field      | Type   | Required | Description                   |
|------------|--------|----------|-------------------------------|
| `dn`       | string | Yes      | Distinguished Name to bind as |
| `password` | string | Yes      | Password for authentication   |

#### Response (Success)

```json
{
  "success": true,
  "token": "eyJhbGciOiJIUzI1NiIsInR5cCI6IkpXVCJ9.eyJkbiI6ImNuPWFkbWluLGRjPWV4YW1wbGUsZGM9Y29tIiwiaWF0IjoxNzA1MzEyMjAwLCJleHAiOjE3MDUzOTg2MDB9.signature"
}
```

#### Response (Failure)

A wrong password, an unknown DN and an account without a password get the same answer:

```json
{
  "error": "invalid_credentials",
  "code": 401,
  "message": "invalid credentials"
}
```

#### Response (Account Disabled or Locked)

If the password is correct but the account is disabled:

```json
{
  "error": "account_disabled",
  "code": 401,
  "message": "account is disabled"
}
```

A locked account gets the error `account_locked`. Too many failed logins or `oba user lock` lock an account.

A correct password that is older than `security.passwordPolicy.maxAge` gets the error `password_expired`. See [Expired Passwords](security.md#expired-passwords).

#### Example

```bash
curl -X POST http://localhost:8080/api/v1/auth/bind \
  -H "Content-Type: application/json" \
  -d '{
    "dn": "cn=admin,dc=example,dc=com",
    "password": "admin"
  }'
```

---

### Get the Session Owner

Return the DN of the user of the token or cookie. Without a valid session the answer is `401`.

```
GET /api/v1/auth/whoami
```

```json
{
  "dn": "cn=admin,dc=example,dc=com"
}
```

---

### Get Public Configuration

Retrieve public configuration without authentication. Useful for clients that need to know the baseDN before authenticating.

#### Request

```
GET /api/v1/config/public
```

No authentication required.

#### Response

```json
{
  "baseDN": "dc=example,dc=com"
}
```

#### Example

```bash
curl http://localhost:8080/api/v1/config/public
```

---

### Access Rights

The endpoints for entries obey the ACL rules, as LDAP does (see the Security Guide). An operation that no rule allows gets `403 insufficient_access`. Entries and attributes that the user may not read are missing in answers, so a hidden entry gives `404`. No answer contains `userPassword`.

### Get Entry

Retrieve a single LDAP entry by its DN.

#### Request

```
GET /api/v1/entries/{dn}
```

The `{dn}` parameter must be URL-encoded.

#### Response

```json
{
  "dn": "cn=john,ou=users,dc=example,dc=com",
  "attributes": {
    "cn": ["john"],
    "sn": ["Doe"],
    "mail": ["john@example.com"],
    "objectClass": ["person", "inetOrgPerson"]
  }
}
```

#### Example

```bash
# Get entry for cn=john,ou=users,dc=example,dc=com
curl "http://localhost:8080/api/v1/entries/cn%3Djohn%2Cou%3Dusers%2Cdc%3Dexample%2Cdc%3Dcom" \
  -H "Authorization: Bearer $TOKEN"
```

---

### Search

Search for LDAP entries with pagination and attribute filtering.

#### Request

```
GET /api/v1/search
```

#### Query Parameters

| Parameter    | Type   | Default | Description                                  |
|--------------|--------|---------|----------------------------------------------|
| `baseDN`     | string | -       | Base DN for the search (required)            |
| `scope`      | string | `sub`   | Search scope: `base`, `one`, or `sub`        |
| `filter`     | string | `*`     | LDAP filter (RFC 4515 syntax)                |
| `attributes` | string | -       | Comma-separated list of attributes to return |
| `offset`     | int    | `0`     | Number of entries to skip (pagination)       |
| `limit`      | int    | `0`     | Maximum entries to return (0 = unlimited)    |
| `timeLimit`  | int    | `0`     | Search timeout in seconds (0 = no limit)     |

#### Attribute Names

A request can use any name of an attribute, in any case, or its OID: `cn`, `commonName` and `2.5.4.3` are the same attribute. A response always has the standard spelling, such as `givenName` and `objectClass`. A name also finds the more specific attributes: `cn` returns `cn;lang-tr`, and `name` returns `cn` and `sn`. In `attributes`, `*` stands for all user attributes and `+` for all operational attributes. Without a list the response has both.

#### Attribute Values

A value that is text is a JSON string. JSON cannot hold other bytes, so a value that is not valid UTF-8 is an object with the standard Base64 form (RFC 4648, with padding). Photos and certificates always have this form:

```json
{
  "cn": ["John Doe"],
  "jpegPhoto": [{"base64": "/9j/4AAQSkZJRg=="}]
}
```

Every endpoint that takes values accepts both forms for each attribute: add, modify, compare and bulk. A program can thus read an entry and write its values back without a change. Another form gives `invalid_request`.

#### LDAP Filter Syntax

The filter parameter supports RFC 4515 LDAP filter syntax:

| Filter Type | Syntax                  | Example                          |
|-------------|-------------------------|----------------------------------|
| Equality    | `(attr=value)`          | `(cn=john)`                      |
| Presence    | `(attr=*)`              | `(mail=*)`                       |
| Substring   | `(attr=*value*)`        | `(cn=*doe*)`                     |
| Greater/Eq  | `(attr>=value)`         | `(uidNumber>=1000)`              |
| Less/Eq     | `(attr<=value)`         | `(uidNumber<=2000)`              |
| Approx      | `(attr~=value)`         | `(cn~=jon)`                      |
| Extensible  | `(attr:dn:rule:=value)` | `(cn:caseExactMatch:=John)`      |
| AND         | `(&(filter1)(filter2))` | `(&(objectClass=person)(cn=j*))` |
| OR          | `(|(filter1)(filter2))` | `(|(cn=john)(cn=jane))`          |
| NOT         | `(!(filter))`           | `(!(objectClass=groupOfNames))`  |

Each attribute has its own rule for the comparison (RFC 4517):

- For names such as `cn`, `uid` and `mail` the case and the number of spaces do not count. For `labeledURI` and `homeDirectory` the case counts. A telephone number matches with and without spaces and hyphens.
- `>=` and `<=` need an attribute with an order: numbers such as `uidNumber`, times such as `createTimestamp`, `entryUUID` and `dnQualifier`. Numbers compare by their value.
- `~=` gives the same result as `=`.
- `:=` compares by the matching rule that the filter names, by its name or its OID. `(cn:caseExactMatch:=John)` finds `John` but not `john`. Without an attribute, as in `(:caseExactMatch:=John)`, it looks at every attribute that the rule fits. With `:dn`, as in `(ou:dn:=sales)`, it also looks at the names in the DN, so it finds `ou=sales` and every entry below it. An unknown rule, or one that does not fit the attribute, makes the part undefined.
- `(&)` is always true and `(|)` is always false (RFC 4526).
- A value must write `*`, `(`, `)` and `\` as `\2a`, `\28`, `\29` and `\5c`. A filter with one of them in another place gives `invalid_filter`.
- A part of a filter is undefined when the server does not know the attribute or the object class, when the value has a wrong syntax, or when the attribute has no rule for the comparison. An undefined part finds nothing, and `!` of it finds nothing either.

#### Search Scopes

| Scope  | Description                                 |
|--------|---------------------------------------------|
| `base` | Search only the base DN entry               |
| `one`  | Search one level below the base DN          |
| `sub`  | Search the entire subtree below the base DN |

#### Response

```json
{
  "entries": [
    {
      "dn": "cn=john,ou=users,dc=example,dc=com",
      "attributes": {
        "cn": ["john"],
        "sn": ["Doe"],
        "mail": ["john@example.com"]
      }
    },
    {
      "dn": "cn=jane,ou=users,dc=example,dc=com",
      "attributes": {
        "cn": ["jane"],
        "sn": ["Smith"],
        "mail": ["jane@example.com"]
      }
    }
  ],
  "totalCount": 50,
  "offset": 0,
  "limit": 10,
  "hasMore": true
}
```

#### Response Fields

| Field        | Type  | Description                             |
|--------------|-------|-----------------------------------------|
| `entries`    | array | Array of matching entries               |
| `totalCount` | int   | Total number of matching entries        |
| `offset`     | int   | Current offset                          |
| `limit`      | int   | Current limit                           |
| `hasMore`    | bool  | Whether more entries exist beyond limit |

#### Examples

Basic search:

```bash
curl "http://localhost:8080/api/v1/search?baseDN=dc=example,dc=com&scope=sub" \
  -H "Authorization: Bearer $TOKEN"
```

With pagination:

```bash
curl "http://localhost:8080/api/v1/search?baseDN=dc=example,dc=com&offset=10&limit=10" \
  -H "Authorization: Bearer $TOKEN"
```

With attribute filtering:

```bash
curl "http://localhost:8080/api/v1/search?baseDN=dc=example,dc=com&attributes=cn,mail,sn" \
  -H "Authorization: Bearer $TOKEN"
```

With filter:

```bash
# Find all users
curl "http://localhost:8080/api/v1/search?baseDN=dc=example,dc=com&filter=(objectClass=person)" \
  -H "Authorization: Bearer $TOKEN"

# Find users with specific name pattern
curl "http://localhost:8080/api/v1/search?baseDN=dc=example,dc=com&filter=(cn=john*)" \
  -H "Authorization: Bearer $TOKEN"

# Complex filter with AND
curl "http://localhost:8080/api/v1/search?baseDN=dc=example,dc=com&filter=(%26(objectClass=person)(mail=*))" \
  -H "Authorization: Bearer $TOKEN"
```

With time limit:

```bash
curl "http://localhost:8080/api/v1/search?baseDN=dc=example,dc=com&timeLimit=5" \
  -H "Authorization: Bearer $TOKEN"
```

---

### Streaming Search

Stream search results as NDJSON (Newline Delimited JSON) for large result sets. Each entry is sent as a separate JSON object on its own line, allowing clients to process results incrementally.

#### Request

```
GET /api/v1/search/stream
```

#### Query Parameters

| Parameter | Type   | Default | Description                               |
|-----------|--------|---------|-------------------------------------------|
| `baseDN`  | string | -       | Base DN for the search (required)         |
| `scope`   | string | `sub`   | Search scope: `base`, `one`, or `sub`     |
| `filter`  | string | `*`     | LDAP filter (RFC 4515 syntax, see Search) |

#### Response Headers

```
Content-Type: application/x-ndjson
Transfer-Encoding: chunked
X-Content-Type-Options: nosniff
```

#### Response Format

Each line is a separate JSON object:

```
{"dn":"cn=john,ou=users,dc=example,dc=com","attributes":{"cn":["john"],"sn":["Doe"]}}
{"dn":"cn=jane,ou=users,dc=example,dc=com","attributes":{"cn":["jane"],"sn":["Smith"]}}
{"done":true,"count":2}
```

The final line contains `"done": true` and the total count.

#### Example

```bash
curl "http://localhost:8080/api/v1/search/stream?baseDN=dc=example,dc=com&scope=sub" \
  -H "Authorization: Bearer $TOKEN"
```

#### Processing NDJSON in Different Languages

JavaScript:

```javascript
const response = await fetch('/api/v1/search/stream?baseDN=dc=example,dc=com', {
  headers: { 'Authorization': `Bearer ${token}` }
});

const reader = response.body.getReader();
const decoder = new TextDecoder();
let buffer = '';

while (true) {
  const { done, value } = await reader.read();
  if (done) break;
  
  buffer += decoder.decode(value, { stream: true });
  const lines = buffer.split('\n');
  buffer = lines.pop();
  
  for (const line of lines) {
    if (line.trim()) {
      const entry = JSON.parse(line);
      if (entry.done) {
        console.log(`Total entries: ${entry.count}`);
      } else {
        console.log(`Entry: ${entry.dn}`);
      }
    }
  }
}
```

Python:

```python
import requests
import json

response = requests.get(
    'http://localhost:8080/api/v1/search/stream',
    params={'baseDN': 'dc=example,dc=com'},
    headers={'Authorization': f'Bearer {token}'},
    stream=True
)

for line in response.iter_lines():
    if line:
        entry = json.loads(line)
        if entry.get('done'):
            print(f"Total entries: {entry['count']}")
        else:
            print(f"Entry: {entry['dn']}")
```

---

### Add Entry

Create a new LDAP entry.

#### Request

```
POST /api/v1/entries
```

#### Request Body

```json
{
  "dn": "cn=newuser,ou=users,dc=example,dc=com",
  "attributes": {
    "objectClass": ["person", "inetOrgPerson"],
    "cn": ["newuser"],
    "sn": ["User"],
    "mail": ["newuser@example.com"]
  }
}
```

| Field        | Type   | Required | Description                     |
|--------------|--------|----------|---------------------------------|
| `dn`         | string | Yes      | Distinguished Name for entry    |
| `attributes` | object | Yes      | Map of attribute name to values |

#### Response

HTTP Status: `201 Created`

```json
{
  "dn": "cn=newuser,ou=users,dc=example,dc=com",
  "attributes": {
    "objectClass": ["person", "inetOrgPerson"],
    "cn": ["newuser"],
    "sn": ["User"],
    "mail": ["newuser@example.com"],
    "createTimestamp": ["20240115T103000Z"],
    "creatorsName": ["cn=admin,dc=example,dc=com"]
  }
}
```

The response includes a `Location` header with the URL of the new entry.

#### Example

```bash
curl -X POST http://localhost:8080/api/v1/entries \
  -H "Authorization: Bearer $TOKEN" \
  -H "Content-Type: application/json" \
  -d '{
    "dn": "cn=newuser,ou=users,dc=example,dc=com",
    "attributes": {
      "objectClass": ["person", "inetOrgPerson"],
      "cn": ["newuser"],
      "sn": ["User"],
      "mail": ["newuser@example.com"]
    }
  }'
```

---

### Modify Entry

Change attributes of an existing LDAP entry. Attributes that the request does not name stay as they are. There is no PUT for an entry: it gives `405 Method Not Allowed`.

#### Request

```
PATCH /api/v1/entries/{dn}
```

The `{dn}` parameter must be URL-encoded.

#### Request Body

```json
{
  "changes": [
    {
      "operation": "replace",
      "attribute": "mail",
      "values": ["newemail@example.com"]
    },
    {
      "operation": "add",
      "attribute": "telephoneNumber",
      "values": ["+1-555-1234"]
    },
    {
      "operation": "delete",
      "attribute": "description",
      "values": []
    }
  ]
}
```

#### Modification Operations

| Operation | Description                                           |
|-----------|-------------------------------------------------------|
| `add`     | Add values to an attribute (creates if not exists)    |
| `delete`  | Delete values from an attribute (or entire attribute) |
| `replace` | Replace all values of an attribute                    |

- All changes of a request take effect together, or none of them does.
- A `delete` of an attribute or value that the entry does not have gives `no_such_attribute`. A `replace` with an empty list removes the attribute and allows that it is missing.
- A value that the attribute already has gives `value_exists`. For attributes such as `mail`, `cn` and `uid` the case does not count.
- An attribute without an equality rule, such as `jpegPhoto`, can only be added, replaced or deleted as a whole. A change of single values gives `inappropriate_matching`.
- A change that removes the value of the RDN, such as the `uid` of `uid=john,ou=users,...`, gives `not_allowed_on_rdn`. Use the move endpoint to rename an entry.

#### Change Object Fields

| Field       | Type    | Required | Description                                       |
|-------------|---------|----------|---------------------------------------------------|
| `operation` | string  | Yes      | Operation type: `add`, `delete`, `replace`        |
| `attribute` | string  | Yes      | Attribute name to modify                          |
| `values`    | []value | Yes      | [Values](#attribute-values) to add/delete/replace |

#### Response

HTTP Status: `200 OK`

Returns the modified entry:

```json
{
  "dn": "cn=john,ou=users,dc=example,dc=com",
  "attributes": {
    "cn": ["john"],
    "mail": ["newemail@example.com"],
    "telephoneNumber": ["+1-555-1234"],
    "modifyTimestamp": ["20240115T110000Z"],
    "modifiersName": ["cn=admin,dc=example,dc=com"]
  }
}
```

#### Examples

Replace an attribute:

```bash
curl -X PATCH "http://localhost:8080/api/v1/entries/cn%3Djohn%2Cou%3Dusers%2Cdc%3Dexample%2Cdc%3Dcom" \
  -H "Authorization: Bearer $TOKEN" \
  -H "Content-Type: application/json" \
  -d '{
    "changes": [
      {"operation": "replace", "attribute": "mail", "values": ["john.doe@example.com"]}
    ]
  }'
```

Add multiple values:

```bash
curl -X PATCH "http://localhost:8080/api/v1/entries/cn%3Djohn%2Cou%3Dusers%2Cdc%3Dexample%2Cdc%3Dcom" \
  -H "Authorization: Bearer $TOKEN" \
  -H "Content-Type: application/json" \
  -d '{
    "changes": [
      {"operation": "add", "attribute": "telephoneNumber", "values": ["+1-555-1234", "+1-555-5678"]}
    ]
  }'
```

Delete an attribute:

```bash
curl -X PATCH "http://localhost:8080/api/v1/entries/cn%3Djohn%2Cou%3Dusers%2Cdc%3Dexample%2Cdc%3Dcom" \
  -H "Authorization: Bearer $TOKEN" \
  -H "Content-Type: application/json" \
  -d '{
    "changes": [
      {"operation": "delete", "attribute": "description", "values": []}
    ]
  }'
```

---

### Delete Entry

Delete an LDAP entry.

#### Request

```
DELETE /api/v1/entries/{dn}
```

The `{dn}` parameter must be URL-encoded.

#### Response

HTTP Status: `204 No Content`

No response body is returned on successful deletion.

#### Example

```bash
curl -X DELETE "http://localhost:8080/api/v1/entries/cn%3Djohn%2Cou%3Dusers%2Cdc%3Dexample%2Cdc%3Dcom" \
  -H "Authorization: Bearer $TOKEN"
```

#### Error Response

If the entry has children (non-leaf entry):

```json
{
  "error": "not_allowed_on_non_leaf",
  "code": 409,
  "message": "operation not allowed on non-leaf entry"
}
```

The delete also removes the links to the entry, such as its `member` value in a group. When another entry must keep its link, for example because the entry is the only member of a group, nothing changes and the message names that entry:

```json
{
  "error": "link_required",
  "code": 409,
  "message": "backend: the entry is the only member of a group, or another entry cannot be without a link to it: cn=staff,ou=groups,dc=example,dc=com"
}
```

---

### Modify DN (Move/Rename)

Rename an entry or move it to a different location in the directory tree. The entries below it move too, and links to all of them, such as the `member` values of groups, get the new names.

#### Request

```
POST /api/v1/entries/{dn}/move
```

The `{dn}` parameter must be URL-encoded.

#### Request Body

```json
{
  "newRDN": "cn=newname",
  "deleteOldRDN": true,
  "newSuperior": "ou=newparent,dc=example,dc=com"
}
```

| Field          | Type   | Required | Description                                     |
|----------------|--------|----------|-------------------------------------------------|
| `newRDN`       | string | Yes      | New Relative Distinguished Name                 |
| `deleteOldRDN` | bool   | No       | Delete old RDN attribute value (default: false) |
| `newSuperior`  | string | No       | New parent DN (for moving entry)                |

#### Response

HTTP Status: `200 OK`

Returns the entry with its new DN:

```json
{
  "dn": "cn=newname,ou=newparent,dc=example,dc=com",
  "attributes": {
    "cn": ["newname"],
    "sn": ["User"],
    "mail": ["user@example.com"]
  }
}
```

The response includes a `Location` header with the URL of the entry at its new location.

#### Examples

Rename an entry:

```bash
curl -X POST "http://localhost:8080/api/v1/entries/cn%3Djohn%2Cou%3Dusers%2Cdc%3Dexample%2Cdc%3Dcom/move" \
  -H "Authorization: Bearer $TOKEN" \
  -H "Content-Type: application/json" \
  -d '{
    "newRDN": "cn=john.doe",
    "deleteOldRDN": true
  }'
```

Move an entry to a different OU:

```bash
curl -X POST "http://localhost:8080/api/v1/entries/cn%3Djohn%2Cou%3Dusers%2Cdc%3Dexample%2Cdc%3Dcom/move" \
  -H "Authorization: Bearer $TOKEN" \
  -H "Content-Type: application/json" \
  -d '{
    "newRDN": "cn=john",
    "newSuperior": "ou=managers,dc=example,dc=com"
  }'
```

---

### Disable Entry

Disable a user account. Disabled accounts cannot authenticate via LDAP bind or REST API.

#### Request

```
POST /api/v1/entries/{dn}/disable
```

The `{dn}` parameter must be URL-encoded.

#### Response

```json
{
  "success": true,
  "disabled": true
}
```

#### Example

```bash
curl -X POST "http://localhost:8080/api/v1/entries/uid%3Djohn%2Cou%3Dusers%2Cdc%3Dexample%2Cdc%3Dcom/disable" \
  -H "Authorization: Bearer $TOKEN"
```

#### Notes

- Sets the `obaDisabled` attribute to `TRUE` on the entry
- Disabled users receive "account is disabled" error when attempting to bind
- Use the enable endpoint to re-enable the account

---

### Enable Entry

Enable a previously disabled user account.

#### Request

```
POST /api/v1/entries/{dn}/enable
```

The `{dn}` parameter must be URL-encoded.

#### Response

```json
{
  "success": true,
  "disabled": false
}
```

#### Example

```bash
curl -X POST "http://localhost:8080/api/v1/entries/uid%3Djohn%2Cou%3Dusers%2Cdc%3Dexample%2Cdc%3Dcom/enable" \
  -H "Authorization: Bearer $TOKEN"
```

#### Notes

- Removes the `obaDisabled` attribute from the entry
- User can authenticate again after being enabled

---

### Unlock Account

Unlock a user account that was locked due to too many failed authentication attempts.

#### Request

```
POST /api/v1/entries/{dn}/unlock
```

The `{dn}` parameter must be URL-encoded.

#### Response

```json
{
  "success": true,
  "locked": false
}
```

#### Example

```bash
curl -X POST "http://localhost:8080/api/v1/entries/uid%3Djohn%2Cou%3Dusers%2Cdc%3Dexample%2Cdc%3Dcom/unlock" \
  -H "Authorization: Bearer $TOKEN"
```

#### Notes

- Clears the failed authentication attempt counter for the account
- User can authenticate again immediately after unlocking
- This is different from enabling a disabled account (see Enable Entry)

---

### Get Lock Status

Check if a user account is locked due to too many failed authentication attempts.

#### Request

```
GET /api/v1/entries/{dn}/lock-status
```

The `{dn}` parameter must be URL-encoded.

#### Response

```json
{
  "dn": "uid=john,ou=users,dc=example,dc=com",
  "locked": true
}
```

#### Example

```bash
curl "http://localhost:8080/api/v1/entries/uid%3Djohn%2Cou%3Dusers%2Cdc%3Dexample%2Cdc%3Dcom/lock-status" \
  -H "Authorization: Bearer $TOKEN"
```

#### Notes

- Returns `locked: true` if the account has exceeded the maximum failed authentication attempts
- Lock status is separate from disabled status (obaDisabled attribute)
- Accounts are automatically unlocked after the lockout duration expires

---

### Get the Lock Status of Many Accounts

Check up to 1000 accounts with one request. Each account follows the access rules like a single request.

#### Request

```
POST /api/v1/lock-status
```

```json
{
  "dns": [
    "uid=john,ou=users,dc=example,dc=com",
    "cn=backup,ou=services,dc=example,dc=com"
  ]
}
```

#### Response

The accounts have the order of the request. An account that the server cannot answer for has the error code of a single request.

```json
{
  "accounts": [
    { "dn": "uid=john,ou=users,dc=example,dc=com", "locked": true },
    { "dn": "cn=backup,ou=services,dc=example,dc=com", "locked": false, "error": "insufficient_access" }
  ]
}
```

---

### Compare

Compare an attribute value in an entry.

#### Request

```
POST /api/v1/compare
```

#### Request Body

```json
{
  "dn": "cn=john,ou=users,dc=example,dc=com",
  "attribute": "mail",
  "value": "john@example.com"
}
```

| Field       | Type   | Required | Description                                   |
|-------------|--------|----------|-----------------------------------------------|
| `dn`        | string | Yes      | DN of the entry to compare                    |
| `attribute` | string | Yes      | Attribute name to compare                     |
| `value`     | value  | Yes      | [Value](#attribute-values) to compare against |

#### Response

```json
{
  "match": true
}
```

| Field   | Type | Description                                |
|---------|------|--------------------------------------------|
| `match` | bool | `true` if value matches, `false` otherwise |

The type of the attribute decides which values are equal. For `mail`, `cn` and `uid` the case does not count. An entry without the attribute gives `false`.

#### Example

```bash
curl -X POST http://localhost:8080/api/v1/compare \
  -H "Authorization: Bearer $TOKEN" \
  -H "Content-Type: application/json" \
  -d '{
    "dn": "cn=john,ou=users,dc=example,dc=com",
    "attribute": "mail",
    "value": "john@example.com"
  }'
```

---

### Bulk Operations

Perform multiple LDAP operations in a single request. Useful for batch processing and data migration.

#### Request

```
POST /api/v1/bulk
```

#### Request Body

```json
{
  "stopOnError": false,
  "operations": [
    {
      "operation": "add",
      "dn": "cn=user1,ou=users,dc=example,dc=com",
      "attributes": {
        "objectClass": ["person"],
        "cn": ["user1"],
        "sn": ["User One"]
      }
    },
    {
      "operation": "add",
      "dn": "cn=user2,ou=users,dc=example,dc=com",
      "attributes": {
        "objectClass": ["person"],
        "cn": ["user2"],
        "sn": ["User Two"]
      }
    },
    {
      "operation": "modify",
      "dn": "cn=existing,ou=users,dc=example,dc=com",
      "changes": [
        {"operation": "replace", "attribute": "mail", "values": ["new@example.com"]}
      ]
    },
    {
      "operation": "delete",
      "dn": "cn=olduser,ou=users,dc=example,dc=com"
    }
  ]
}
```

#### Request Fields

| Field         | Type  | Required | Description                                     |
|---------------|-------|----------|-------------------------------------------------|
| `stopOnError` | bool  | No       | Stop processing on first error (default: false) |
| `operations`  | array | Yes      | Array of operations to perform                  |

#### Operation Types

| Operation | Required Fields    | Description        |
|-----------|--------------------|--------------------|
| `add`     | `dn`, `attributes` | Create a new entry |
| `modify`  | `dn`, `changes`    | Modify an entry    |
| `delete`  | `dn`               | Delete an entry    |

#### Response

HTTP Status varies based on results:
- `200 OK` - All operations succeeded
- `207 Multi-Status` - Some operations failed
- `400 Bad Request` - All operations failed

```json
{
  "success": true,
  "totalCount": 4,
  "succeeded": 4,
  "failed": 0,
  "results": [
    {
      "index": 0,
      "dn": "cn=user1,ou=users,dc=example,dc=com",
      "operation": "add",
      "success": true
    },
    {
      "index": 1,
      "dn": "cn=user2,ou=users,dc=example,dc=com",
      "operation": "add",
      "success": true
    },
    {
      "index": 2,
      "dn": "cn=existing,ou=users,dc=example,dc=com",
      "operation": "modify",
      "success": true
    },
    {
      "index": 3,
      "dn": "cn=olduser,ou=users,dc=example,dc=com",
      "operation": "delete",
      "success": true
    }
  ]
}
```

#### Response Fields

| Field        | Type  | Description                        |
|--------------|-------|------------------------------------|
| `success`    | bool  | `true` if all operations succeeded |
| `totalCount` | int   | Total number of operations         |
| `succeeded`  | int   | Number of successful operations    |
| `failed`     | int   | Number of failed operations        |
| `results`    | array | Detailed result for each operation |

#### Result Object Fields

| Field        | Type   | Description                  |
|--------------|--------|------------------------------|
| `index`      | int    | Operation index (0-based)    |
| `dn`         | string | DN of the entry              |
| `operation`  | string | Operation type               |
| `success`    | bool   | Whether operation succeeded  |
| `error`      | string | Error message (if failed)    |
| `resultCode` | int    | LDAP result code (if failed) |

#### Example with Mixed Results

Request:

```bash
curl -X POST http://localhost:8080/api/v1/bulk \
  -H "Authorization: Bearer $TOKEN" \
  -H "Content-Type: application/json" \
  -d '{
    "stopOnError": false,
    "operations": [
      {
        "operation": "add",
        "dn": "cn=newuser,ou=users,dc=example,dc=com",
        "attributes": {
          "objectClass": ["person"],
          "cn": ["newuser"],
          "sn": ["New User"]
        }
      },
      {
        "operation": "delete",
        "dn": "cn=nonexistent,ou=users,dc=example,dc=com"
      }
    ]
  }'
```

Response (207 Multi-Status):

```json
{
  "success": false,
  "totalCount": 2,
  "succeeded": 1,
  "failed": 1,
  "results": [
    {
      "index": 0,
      "dn": "cn=newuser,ou=users,dc=example,dc=com",
      "operation": "add",
      "success": true
    },
    {
      "index": 1,
      "dn": "cn=nonexistent,ou=users,dc=example,dc=com",
      "operation": "delete",
      "success": false,
      "error": "entry not found",
      "resultCode": 32
    }
  ]
}
```

#### Stop on Error Behavior

When `stopOnError` is `true`, processing stops at the first error and remaining operations are marked as skipped:

```json
{
  "success": false,
  "totalCount": 3,
  "succeeded": 1,
  "failed": 2,
  "results": [
    {
      "index": 0,
      "dn": "cn=user1,dc=example,dc=com",
      "operation": "add",
      "success": true
    },
    {
      "index": 1,
      "dn": "cn=duplicate,dc=example,dc=com",
      "operation": "add",
      "success": false,
      "error": "entry already exists",
      "resultCode": 68
    },
    {
      "index": 2,
      "dn": "cn=user3,dc=example,dc=com",
      "operation": "add",
      "success": false,
      "error": "skipped due to previous error"
    }
  ]
}
```

---

### ACL Management

Manage Access Control List (ACL) rules via REST API. These endpoints require admin authentication (rootDN).

#### Get ACL Configuration

Retrieve the complete ACL configuration including rules and statistics.

```
GET /api/v1/acl
```

Response:

```json
{
  "defaultPolicy": "deny",
  "rules": [
    {
      "target": "*",
      "subject": "cn=admin,dc=example,dc=com",
      "scope": "subtree",
      "rights": ["all"],
      "deny": false
    },
    {
      "target": "dc=example,dc=com",
      "subject": "authenticated",
      "scope": "subtree",
      "rights": ["read", "search"],
      "deny": false
    }
  ],
  "stats": {
    "ruleCount": 2,
    "lastReload": "2026-02-21T10:00:00Z",
    "reloadCount": 5,
    "filePath": "/var/lib/oba/acl.yaml"
  }
}
```

#### List ACL Rules

```
GET /api/v1/acl/rules
```

Response:

```json
{
  "rules": [...],
  "count": 3
}
```

#### Get Single Rule

```
GET /api/v1/acl/rules/{index}
```

Response:

```json
{
  "target": "dc=example,dc=com",
  "subject": "authenticated",
  "scope": "subtree",
  "rights": ["read", "search"],
  "deny": false
}
```

#### Add ACL Rule

```
POST /api/v1/acl/rules
```

Request:

```json
{
  "rule": {
    "target": "ou=users,dc=example,dc=com",
    "subject": "cn=readonly,dc=example,dc=com",
    "scope": "subtree",
    "rights": ["read", "search"],
    "deny": false
  },
  "index": -1
}
```

The `index` field is optional. Use `-1` or omit to append at the end.

Response:

```json
{
  "message": "rule added",
  "rule": {...},
  "saved": true
}
```

The server stores each change (add, update, delete, default policy) in its database, so the change stays active after a restart. A server without other members also writes it to the ACL file. `saved` is `false`, and `saveError` gives the reason, when the file cannot be written or holds an edit that is not active. Only the file is then behind.

#### Update ACL Rule

```
PUT /api/v1/acl/rules/{index}
```

Request:

```json
{
  "target": "ou=users,dc=example,dc=com",
  "subject": "authenticated",
  "scope": "subtree",
  "rights": ["read", "write", "search"],
  "deny": false
}
```

#### Delete ACL Rule

```
DELETE /api/v1/acl/rules/{index}
```

Response:

```json
{
  "message": "rule deleted",
  "saved": true
}
```

An index without a rule gives `404`.

#### Set Default Policy

```
PUT /api/v1/acl/default
```

Request:

```json
{
  "policy": "deny"
}
```

Valid values: `allow`, `deny`

#### Reload ACL from File

```
POST /api/v1/acl/reload
```

Response:

```json
{
  "message": "ACL reloaded",
  "ruleCount": 3,
  "reloadCount": 6
}
```

In a cluster the answer is 409 after the first ACL change through the REST API, because the cluster then has its own rules.

#### Save ACL to File

```
POST /api/v1/acl/save
```

Response:

```json
{
  "message": "ACL saved",
  "filePath": "/var/lib/oba/acl.yaml"
}
```

#### Validate ACL Configuration

```
POST /api/v1/acl/validate
```

Request:

```json
{
  "defaultPolicy": "deny",
  "rules": [
    {
      "target": "dc=example,dc=com",
      "subject": "authenticated",
      "scope": "subtree",
      "rights": ["read"]
    }
  ]
}
```

Response (valid):

```json
{
  "valid": true,
  "message": "ACL configuration is valid"
}
```

Response (invalid):

```json
{
  "valid": false,
  "errors": ["rule 0: missing subject"]
}
```

#### ACL Rule Fields

| Field        | Type     | Required | Description                                                                                              |
|--------------|----------|----------|----------------------------------------------------------------------------------------------------------|
| `target`     | string   | Yes      | DN pattern this rule applies to (`*` for all)                                                            |
| `subject`    | string   | Yes      | Who this rule applies to (DN, `authenticated`, `anonymous`, `self`)                                      |
| `scope`      | string   | No       | `base`, `one`, or `subtree` (default: `subtree`)                                                         |
| `rights`     | []string | Yes      | Access rights: `read`, `write`, `add`, `delete`, `search`, `compare`, `all`, `proxy` (not part of `all`) |
| `attributes` | []string | No       | Specific attributes (empty = all)                                                                        |
| `deny`       | bool     | No       | `true` for deny rule, `false` for allow                                                                  |

#### Cluster Mode ACL Replication

The rules are part of the replicated data, so every member of a cluster uses the same rules. The ACL file gives the rules until the first change through the REST API. After that change the files of the members have no effect, and no member writes to its file on its own.

| Operation          | Effect in a cluster                                |
|--------------------|----------------------------------------------------|
| Add rule           | On all members                                     |
| Update rule        | On all members                                     |
| Delete rule        | On all members                                     |
| Set default policy | On all members                                     |
| Reload from file   | 409 after the first change through the REST API    |
| Save to file       | Writes the current rules to the file of one member |

---

### Schema Management

Add and remove the own attributes of the company without a restart. A change holds on all members of a cluster. These endpoints require admin authentication (rootDN). See [Schema](configuration.md#schema) for the rules. The complete schema, with the standard definitions, is in the entry `cn=subschema`.

#### Get the Own Definitions

```
GET /api/v1/schema
```

```json
{
  "attributes": [
    {
      "oid": "2.25.209388201337462215413811423412341234123",
      "name": "sicilNo",
      "type": "text",
      "singleValue": true,
      "objectClasses": ["companyEmployee"]
    }
  ],
  "objectClasses": [
    {
      "oid": "2.25.118820133746221541381142341234123412341",
      "name": "companyEmployee",
      "attributes": ["sicilNo"]
    }
  ]
}
```

`type` is `text`, `number`, `date` or `boolean`. For an attribute of a schema file with another syntax it is the OID of the syntax.

#### Add an Attribute

```
POST /api/v1/schema/attributes
```

```json
{
  "name": "sicilNo",
  "type": "text",
  "singleValue": true,
  "objectClass": "companyEmployee"
}
```

| Field         | Type   | Required | Description                                                               |
|---------------|--------|----------|---------------------------------------------------------------------------|
| `name`        | string | Yes      | Starts with a letter and has only the letters a to z, digits and hyphens  |
| `type`        | string | Yes      | `text`, `number`, `date` or `boolean`                                     |
| `singleValue` | bool   | No       | `true` when an entry can have only one value                              |
| `objectClass` | string | Yes      | An own class, which then allows the attribute, or the name of a new class |

The answer is `201` with the own definitions. An entry can have the attribute when it has the object class:

```bash
curl -X PATCH "http://localhost:8080/api/v1/entries/uid%3Dalice%2Cou%3Dusers%2Cdc%3Dexample%2Cdc%3Dcom" \
  -H "Authorization: Bearer $TOKEN" \
  -H "Content-Type: application/json" \
  -d '{"changes": [
    {"operation": "add", "attribute": "objectClass", "values": ["companyEmployee"]},
    {"operation": "add", "attribute": "sicilNo", "values": ["4711"]}
  ]}'
```

#### Remove an Attribute or Object Class

```
DELETE /api/v1/schema/{oid}
```

The answer is `200` with the own definitions that are left. When entries use the definition, the answer is `409`:

```json
{
  "error": "definition_in_use",
  "code": 409,
  "message": "schema: the definition is in use, number of entries: 12"
}
```

---

### Config Management

Manage server configuration via REST API. These endpoints require admin authentication (rootDN). Sensitive data (passwords, secrets) are masked in responses.

#### Get Full Configuration

```
GET /api/v1/config
```

Response:

```json
{
  "server": {
    "address": ":1389",
    "maxConnections": 1000,
    "readTimeout": "30s",
    "writeTimeout": "30s"
  },
  "logging": {
    "level": "info",
    "format": "json",
    "output": "stdout"
  },
  "security": {
    "allowPlaintextBind": false,
    "rateLimit": {
      "enabled": true,
      "maxAttempts": 5,
      "lockoutDuration": "15m"
    },
    "passwordPolicy": {
      "enabled": true,
      "minLength": 8,
      "requireUppercase": true,
      "requireLowercase": true,
      "requireDigit": true,
      "requireSpecial": false
    },
    "encryption": {
      "enabled": true,
      "keyFile": "/var/lib/oba/encryption.key"
    }
  },
  "rest": {
    "enabled": true,
    "address": ":8080",
    "rateLimit": 100,
    "tokenTTL": "24h",
    "corsOrigins": ["*"],
    "jwtSecret": "********"
  },
  "storage": {
    "dataDir": "/var/lib/oba",
    "pageSize": 4096,
    "bufferPoolSize": "256MB",
    "checkpointInterval": "5m"
  }
}
```

#### Get Config Section

```
GET /api/v1/config/{section}
```

Available sections: `server`, `logging`, `security`, `rest`, `storage`

Example:

```bash
curl http://localhost:8080/api/v1/config/logging \
  -H "Authorization: Bearer $TOKEN"
```

Response:

```json
{
  "level": "info",
  "format": "json",
  "output": "stdout"
}
```

#### Update Config Section

Update a config section with hot-reload support. Changes are applied immediately without server restart.

```
PATCH /api/v1/config/{section}
```

Hot-reloadable sections and fields:

| Section                   | Fields                                                                              |
|---------------------------|-------------------------------------------------------------------------------------|
| `logging`                 | `level`, `format`                                                                   |
| `server`                  | `maxConnections`, `readTimeout`, `writeTimeout`, `tlsCert`, `tlsKey`, `tlsClientCA` |
| `security.ratelimit`      | `enabled`, `maxAttempts`, `lockoutDuration`                                         |
| `security.passwordpolicy` | All fields                                                                          |
| `rest`                    | `rateLimit`, `tokenTTL`, `corsOrigins`                                              |

Example - Update log level:

```bash
curl -X PATCH http://localhost:8080/api/v1/config/logging \
  -H "Authorization: Bearer $TOKEN" \
  -H "Content-Type: application/json" \
  -d '{"level": "debug"}'
```

Response:

```json
{
  "message": "config section updated",
  "section": "logging",
  "config": {
    "level": "debug",
    "format": "json",
    "output": "stdout"
  },
  "saved": true
}
```

The server stores the change in its database, so the change stays active after a restart. A server without other members also writes it to the config file and rewrites only the lines of the changed settings. When it cannot, `saved` is `false` and `saveError` gives the reason. Only the file is then behind.

In a cluster the change is active on all members. The config files give a setting until its first change through the REST API.

#### Reload Config from File

```
POST /api/v1/config/reload
```

Response:

```json
{
  "message": "config reloaded"
}
```

#### Save Config to File

```
POST /api/v1/config/save
```

Response:

```json
{
  "message": "config saved",
  "filePath": "/var/lib/oba/config.yaml"
}
```

#### Validate Config

```
POST /api/v1/config/validate
```

Request: The JSON structure of `GET /api/v1/config`. A setting that the request leaves out keeps its present value. The request changes nothing.

Response (valid):

```json
{
  "valid": true,
  "message": "config is valid"
}
```

Response (invalid):

```json
{
  "valid": false,
  "errors": ["rest.rateLimit: must be non-negative"]
}
```

---

### Log Management

Query and export server logs. Requires persistent log storage to be enabled (`logging.store.enabled: true`). These endpoints require admin authentication (rootDN).

Each server of a cluster keeps its own logs. These endpoints ask all servers and combine the answers, whichever server gets the request. `node` names the server of an entry or an archive. When a server does not answer within 5 seconds, `missing_nodes` names it: the answer then does not hold its logs, or the change did not reach it.

#### Query Logs

Retrieve logs with filtering and pagination.

```
GET /api/v1/logs
```

#### Query Parameters

| Parameter         | Type   | Default | Description                                   |
|-------------------|--------|---------|-----------------------------------------------|
| `level`           | string | -       | Filter by log level: debug, info, warn, error |
| `source`          | string | -       | Filter by source: ldap, rest                  |
| `user`            | string | -       | Filter by username                            |
| `start_time`      | string | -       | Start time (RFC3339 format)                   |
| `end_time`        | string | -       | End time (RFC3339 format)                     |
| `search`          | string | -       | Search in message and fields                  |
| `include_archive` | bool   | false   | Include archived logs in search               |
| `limit`           | int    | 100     | Maximum entries to return                     |
| `offset`          | int    | 0       | Number of entries to skip                     |

#### Response

```json
{
  "entries": [
    {
      "id": 1708,
      "node": 1,
      "timestamp": "2026-02-21T12:00:00Z",
      "level": "info",
      "message": "bind successful",
      "source": "ldap",
      "user": "admin",
      "fields": {
        "client": "192.168.1.100:54321",
        "dn": "cn=admin,dc=example,dc=com"
      }
    }
  ],
  "total_count": 1500,
  "offset": 0,
  "limit": 100,
  "has_more": true
}
```

#### Examples

```bash
# Get recent logs
curl "http://localhost:8080/api/v1/logs?limit=50" \
  -H "Authorization: Bearer $TOKEN"

# Filter by level
curl "http://localhost:8080/api/v1/logs?level=error" \
  -H "Authorization: Bearer $TOKEN"

# Filter by source
curl "http://localhost:8080/api/v1/logs?source=ldap" \
  -H "Authorization: Bearer $TOKEN"

# Filter by time range
curl "http://localhost:8080/api/v1/logs?start_time=2026-02-21T00:00:00Z&end_time=2026-02-21T23:59:59Z" \
  -H "Authorization: Bearer $TOKEN"

# Filter by user
curl "http://localhost:8080/api/v1/logs?user=admin" \
  -H "Authorization: Bearer $TOKEN"
```

#### Export Logs

Export logs in various formats for external analysis.

```
GET /api/v1/logs/export
```

#### Query Parameters

Same as Query Logs, plus:

| Parameter | Type   | Default | Description                     |
|-----------|--------|---------|---------------------------------|
| `format`  | string | "json"  | Export format: json, csv, jsonl |

#### Response

Returns logs in the requested format with appropriate Content-Type header:
- `json`: `application/json`
- `csv`: `text/csv`
- `jsonl`: `application/x-ndjson`

The CSV has the columns `id`, `timestamp`, `level`, `message`, `request_id`, `node`, `source`, `user` and `fields`. The last one holds JSON. A text that starts with `=`, `+`, `-`, `@`, a tab or a carriage return gets a `'` in front of it, because a spreadsheet would run it as a formula. The JSON formats hold the exact text.

The header `X-Missing-Nodes` names the servers that did not answer.

#### Examples

```bash
# Export as JSON
curl "http://localhost:8080/api/v1/logs/export?format=json" \
  -H "Authorization: Bearer $TOKEN" \
  -o logs.json

# Export as CSV
curl "http://localhost:8080/api/v1/logs/export?format=csv" \
  -H "Authorization: Bearer $TOKEN" \
  -o logs.csv

# Export as JSON lines
curl "http://localhost:8080/api/v1/logs/export?format=jsonl&level=error" \
  -H "Authorization: Bearer $TOKEN" \
  -o errors.jsonl
```

#### Log Entry Fields

| Field       | Type   | Description                           |
|-------------|--------|---------------------------------------|
| `id`        | int    | Identifier, unique on its server      |
| `node`      | int    | Server that wrote the entry           |
| `timestamp` | string | Log timestamp (RFC3339)               |
| `level`     | string | Log level: debug, info, warn, error   |
| `message`   | string | Log message                           |
| `source`    | string | Log source: ldap, rest, system        |
| `user`      | string | Username (if authenticated operation) |
| `fields`    | object | Additional structured fields          |

#### Log Archives

When log archiving is enabled, old logs are automatically archived to compressed files.

##### List Archives

```
GET /api/v1/logs/archives
```

Returns list of all archive files.

```json
{
  "archives": [
    {
      "node": 1,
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

##### Archive Statistics

```
GET /api/v1/logs/archives/stats
```

Returns statistics about all archives.

```json
{
  "enabled": true,
  "archive_count": 5,
  "total_size": 5242880,
  "total_entries": 250000,
  "oldest_archive": "2024-01-01T00:00:00Z",
  "newest_archive": "2024-01-15T00:00:00Z"
}
```

##### Manual Archive

```
POST /api/v1/logs/archive
```

Force immediate archiving of all current logs.

```json
{
  "success": true,
  "archives": [
    {
      "node": 1,
      "name": "logs_20240120_000000_20240120_153000.json.gz",
      "count": 15234
    }
  ]
}
```

##### Cleanup Old Archives

```
POST /api/v1/logs/archives/cleanup
```

Remove archives older than configured `retainDays` at once. Each server also does this itself every hour.

```json
{
  "success": true,
  "deleted": 3
}
```

---

### Cluster Management

`/cluster/health` and `/cluster/ready` need no login, so a load balancer can use them. Only the administrator can change the members. A server without other members answers with `"mode": "standalone"`.

#### Cluster Status

```
GET /api/v1/cluster/status
```

Returns current cluster state and configuration.

```json
{
  "enabled": true,
  "mode": "cluster",
  "nodeId": 1,
  "state": "leader",
  "term": 5,
  "leaderId": 1,
  "leaderAddr": "node1:4445",
  "commitIndex": 1234,
  "lastApplied": 1234,
  "peers": [
    {"id": 1, "addr": "node1:4445"},
    {"id": 2, "addr": "node2:4445"},
    {"id": 3, "addr": "node3:4445"}
  ]
}
```

| Field         | Type   | Description                          |
|---------------|--------|--------------------------------------|
| `enabled`     | bool   | Whether cluster mode is enabled      |
| `mode`        | string | "cluster" or "standalone"            |
| `nodeId`      | int    | This node's ID                       |
| `state`       | string | "leader", "follower", or "candidate" |
| `term`        | int    | Current Raft term                    |
| `leaderId`    | int    | Current leader's node ID             |
| `leaderAddr`  | string | Current leader's Raft address        |
| `commitIndex` | int    | Highest committed log index          |
| `lastApplied` | int    | Highest applied log index            |
| `peers`       | array  | List of all cluster peers            |

#### Cluster Health

```
GET /api/v1/cluster/health
```

Returns `200 OK` while the server runs, also when it knows no leader. Use it to decide if the process must be restarted.

#### Cluster Ready

```
GET /api/v1/cluster/ready
```

- Returns `200 OK` if a load balancer can send requests to this server
- Returns `503 Service Unavailable` if the server has no contact with the majority of the members, if it does not have the present data yet, or if a single server does not take changes yet

Every member can take every request, not only the leader.

#### Get Leader

```
GET /api/v1/cluster/leader
```

Returns information about the current leader.

```json
{
  "leaderId": 1,
  "leaderAddr": "node1:4445",
  "isLeader": true
}
```

#### Add a Member

```
PUT /api/v1/cluster/members/{id}
```

Adds a server to the cluster, or changes the address of a member. Send it to any member. The new server must run with `cluster.join: true` and an empty data directory. It gets the data first and its vote as soon as it has caught up.

```json
{"address": "node4:4445"}
```

#### Remove a Member

```
DELETE /api/v1/cluster/members/{id}
```

Removes a server from the cluster. The others refuse it from then on. Stop it afterwards. Both requests can be repeated without harm.

| Status | Error code                      | Meaning                                                                                 |
|--------|---------------------------------|-----------------------------------------------------------------------------------------|
| 200    | -                               | The change is complete                                                                  |
| 400    | `invalid_member_id`             | The ID is not a positive number                                                         |
| 400    | `invalid_address`               | The address has no host or no valid port                                                |
| 409    | `member_refused`                | The change is not possible, for example on a server without `cluster.enabled`           |
| 503    | `unavailable`, `result_unknown` | No leader made the change within 10 seconds, or its result is not known. Send it again. |

#### Repair User IDs

```
POST /api/v1/cluster/repair/uid?dryRun=true
```

Makes every `uid` unique again, for example after a restore of old data. It also works on a single server. Only the administrator can use it.

**This request can delete entries.** Send it with `dryRun=true` first: the answer lists every step and nothing changes. Without `dryRun`, or with `dryRun=false`, the server makes the changes.

| Action         | When                                                                                           |
|----------------|------------------------------------------------------------------------------------------------|
| `remove_uid`   | An entry outside `ou=users` has a `uid`                                                        |
| `replace_uid`  | The `uid` of a user does not hold the `uid` in the DN. It gets the value of the DN             |
| `delete_entry` | Another user has the same `uid`, or already has the `uid` that this user would get from its DN |

Of several users with the same `uid`, one stays: a person entry before other entries, and the entry with this `uid` in its DN before the others. The `reason` names the entry that stays.

```json
{
  "dryRun": true,
  "scannedEntries": 90,
  "uidEntries": 31,
  "duplicateUIDs": 0,
  "fixed": 0,
  "failed": 0,
  "actions": [
    {
      "dn": "cn=printer,ou=devices,dc=example,dc=com",
      "uid": "printer",
      "action": "remove_uid",
      "reason": "uid attribute outside ou=users",
      "applied": false
    }
  ]
}
```

| Field            | Type  | Description                                                                 |
|------------------|-------|-----------------------------------------------------------------------------|
| `scannedEntries` | int   | Entries of the directory                                                    |
| `uidEntries`     | int   | Entries that have a `uid`                                                   |
| `duplicateUIDs`  | int   | Values that more than one user has                                          |
| `fixed`          | int   | Steps that changed an entry. 0 with `dryRun=true`                           |
| `failed`         | int   | Steps that the server refused. The step has the reason in its `error` field |
| `actions`        | array | The steps. `applied` tells if the step changed the entry                    |

A `dryRun` that is not `true` or `false` gets `400` with the error code `invalid_dry_run`.

---

## Error Handling

All errors are returned as JSON with consistent structure.

### Error Response Format

```json
{
  "error": "error_code",
  "code": 400,
  "message": "Human-readable error message",
  "resultCode": 32
}
```

| Field        | Type   | Description                        |
|--------------|--------|------------------------------------|
| `error`      | string | Machine-readable error code        |
| `code`       | int    | HTTP status code                   |
| `message`    | string | Human-readable error description   |
| `resultCode` | int    | LDAP result code (when applicable) |

### Error Codes

| Error Code                     | HTTP Status | Description                                                          |
|--------------------------------|-------------|----------------------------------------------------------------------|
| `invalid_request`              | 400         | Malformed JSON or missing required field                             |
| `missing_dn`                   | 400         | DN parameter is required                                             |
| `missing_base_dn`              | 400         | baseDN query parameter is required                                   |
| `invalid_dn`                   | 400         | Invalid DN syntax or encoding                                        |
| `invalid_scope`                | 400         | Invalid search scope                                                 |
| `invalid_filter`               | 400         | Invalid search filter syntax                                         |
| `invalid_parameter`            | 400         | Query parameter has a wrong format                                   |
| `invalid_operation`            | 400         | Invalid modify operation                                             |
| `missing_new_rdn`              | 400         | newRDN is required for modifyDN                                      |
| `empty_operations`             | 400         | Bulk request has no operations                                       |
| `unauthorized`                 | 401         | Missing or invalid authentication                                    |
| `invalid_credentials`          | 401         | Invalid DN or password                                               |
| `account_disabled`             | 401         | Account has been disabled                                            |
| `account_locked`               | 401         | Account is locked                                                    |
| `password_expired`             | 401         | Password is older than the policy allows                             |
| `password_refused`             | 400         | New password breaks the password policy or was used before           |
| `insufficient_access`          | 403         | No ACL rule allows the operation                                     |
| `forbidden`                    | 403         | Endpoint is only for the administrator                               |
| `read_only_entry`              | 403         | Only the server changes the entry `cn=subschema`                     |
| `invalid_definition`           | 400         | The schema cannot take the attribute or object class                 |
| `definition_not_found`         | 404         | No own attribute or object class has the OID                         |
| `definition_in_use`            | 409         | Entries or other definitions use the definition                      |
| `below_itself`                 | 400         | An entry cannot move below itself                                    |
| `undefined_attribute_type`     | 400         | The schema does not know the attribute                               |
| `no_such_attribute`            | 400         | The entry lacks the attribute or value                               |
| `inappropriate_matching`       | 400         | The attribute has no equality rule                                   |
| `invalid_attribute_syntax`     | 400         | The value has a wrong syntax                                         |
| `object_class_violation`       | 400         | The object classes do not allow the attribute or require another one |
| `object_class_mods_prohibited` | 400         | The structural object class of an entry cannot change                |
| `single_value`                 | 400         | The attribute takes only one value                                   |
| `read_only_attribute`          | 400         | Only the server sets this attribute                                  |
| `not_allowed_on_rdn`           | 400         | Only a rename can remove an RDN value                                |
| `value_exists`                 | 409         | The attribute already has the value                                  |
| `not_found`                    | 404         | Entry or endpoint not found                                          |
| `method_not_allowed`           | 405         | The path does not have the method, see the `Allow` header            |
| `not_implemented`              | 501         | No endpoint has the method                                           |
| `parent_not_found`             | 404         | Parent of the new entry does not exist                               |
| `new_superior_not_found`       | 404         | New parent of the move does not exist                                |
| `parent_is_alias`              | 409         | An alias cannot have entries below it                                |
| `entry_exists`                 | 409         | Entry already exists                                                 |
| `not_allowed_on_non_leaf`      | 409         | Cannot delete entry with children                                    |
| `entry_too_large`              | 413         | DN over 1024 bytes or entry over 64 MB                               |
| `request_too_large`            | 413         | Body over 96 MB, or over 64 KB for a login                           |
| `time_limit_exceeded`          | 504         | Search time limit exceeded                                           |
| `rate_limited`                 | 429         | Too many requests                                                    |
| `internal_error`               | 500         | Internal server error                                                |
| `unavailable`                  | 503         | No majority, nothing was changed                                     |
| `result_unknown`               | 503         | The change can still take effect                                     |

### LDAP Result Code to HTTP Status Mapping

| LDAP Result Code                  | HTTP Status | Description           |
|-----------------------------------|-------------|-----------------------|
| 0 (Success)                       | 200         | Operation successful  |
| 1 (Operations Error)              | 500         | Internal server error |
| 2 (Protocol Error)                | 400         | Bad request           |
| 3 (Time Limit Exceeded)           | 504         | Gateway timeout       |
| 4 (Size Limit Exceeded)           | 413         | Payload too large     |
| 7 (Auth Method Not Supported)     | 501         | Not implemented       |
| 8 (Stronger Auth Required)        | 401         | Unauthorized          |
| 16 (No Such Attribute)            | 400         | Bad request           |
| 17 (Undefined Attribute Type)     | 400         | Bad request           |
| 18 (Inappropriate Matching)       | 400         | Bad request           |
| 19 (Constraint Violation)         | 400         | Bad request           |
| 20 (Attribute Or Value Exists)    | 409         | Conflict              |
| 21 (Invalid Attribute Syntax)     | 400         | Bad request           |
| 32 (No Such Object)               | 404         | Not found             |
| 34 (Invalid DN Syntax)            | 400         | Bad request           |
| 48 (Inappropriate Authentication) | 401         | Unauthorized          |
| 49 (Invalid Credentials)          | 401         | Unauthorized          |
| 50 (Insufficient Access Rights)   | 403         | Forbidden             |
| 51 (Busy)                         | 503         | Service unavailable   |
| 52 (Unavailable)                  | 503         | Service unavailable   |
| 53 (Unwilling To Perform)         | 400         | Bad request           |
| 54 (Loop Detect)                  | 508         | Loop detected         |
| 64 (Naming Violation)             | 400         | Bad request           |
| 65 (Object Class Violation)       | 400         | Bad request           |
| 66 (Not Allowed On Non-Leaf)      | 409         | Conflict              |
| 67 (Not Allowed On RDN)           | 400         | Bad request           |
| 68 (Entry Already Exists)         | 409         | Conflict              |
| 69 (Object Class Mods Prohibited) | 400         | Bad request           |
| 80 (Other)                        | 500         | Internal server error |

---

## Rate Limiting

The REST API implements token bucket rate limiting per IP address.

### Configuration

```yaml
rest:
  rateLimit: 100  # requests per second per IP
```

Set to `0` to disable rate limiting.

### Behavior

- Each IP address has its own token bucket
- Tokens refill at the configured rate per second
- When tokens are exhausted, requests receive `429 Too Many Requests`

### Rate Limit Response

```
HTTP/1.1 429 Too Many Requests
Retry-After: 1
Content-Type: application/json

{
  "error": "rate_limited",
  "code": 429,
  "message": "too many requests"
}
```

The `Retry-After` header indicates how many seconds to wait before retrying.

### Client IP Detection

The limit counts the address of the connection. It ignores `X-Forwarded-For` and `X-Real-IP`, because a client can write any address there. All clients behind one proxy share one bucket. Every request counts, also one that gets `404`, `405` or an answer to OPTIONS.

---

## CORS Configuration

Cross-Origin Resource Sharing (CORS) is configured to allow browser-based applications to access the API.

### Configuration

```yaml
rest:
  corsOrigins:
    - "https://app.example.com"
    - "https://admin.example.com"
```

Use `"*"` to allow all origins (not recommended for production):

```yaml
rest:
  corsOrigins:
    - "*"
```

### CORS Headers

For allowed origins, the following headers are set:

```
Access-Control-Allow-Origin: https://app.example.com
Access-Control-Allow-Methods: GET, POST, PUT, PATCH, DELETE, OPTIONS
Access-Control-Allow-Headers: Content-Type, Authorization
Access-Control-Allow-Credentials: true
Access-Control-Max-Age: 86400
```

### Preflight Requests

An OPTIONS request needs no login. It gives `204 No Content` with the CORS headers and with the methods of the path in the `Allow` header.

---

## TLS/HTTPS Support

The REST API supports HTTPS using the same TLS certificates as the LDAP server.

### Configuration

```yaml
server:
  tlsCert: "/etc/oba/server.crt"
  tlsKey: "/etc/oba/server.key"

rest:
  enabled: true
  address: ":8080"      # HTTP
  tlsAddress: ":8443"   # HTTPS
```

### TLS Settings

- Minimum TLS version: TLS 1.2
- Certificates are loaded from the paths specified in `server.tlsCert` and `server.tlsKey`

### Example with HTTPS

```bash
curl -k https://localhost:8443/api/v1/health
```

Or with certificate verification:

```bash
curl --cacert /etc/oba/ca.crt https://localhost:8443/api/v1/health
```

---

## Complete Examples

### Example 1: User Management Workflow

```bash
# Set up authentication
TOKEN=$(curl -s -X POST http://localhost:8080/api/v1/auth/bind \
  -H "Content-Type: application/json" \
  -d '{"dn": "cn=admin,dc=example,dc=com", "password": "admin"}' \
  | grep -o '"token":"[^"]*"' | cut -d'"' -f4)

# Create organizational unit
curl -X POST http://localhost:8080/api/v1/entries \
  -H "Authorization: Bearer $TOKEN" \
  -H "Content-Type: application/json" \
  -d '{
    "dn": "ou=users,dc=example,dc=com",
    "attributes": {
      "objectClass": ["organizationalUnit"],
      "ou": ["users"]
    }
  }'

# Create a user
curl -X POST http://localhost:8080/api/v1/entries \
  -H "Authorization: Bearer $TOKEN" \
  -H "Content-Type: application/json" \
  -d '{
    "dn": "cn=john,ou=users,dc=example,dc=com",
    "attributes": {
      "objectClass": ["person", "inetOrgPerson"],
      "cn": ["john"],
      "sn": ["Doe"],
      "mail": ["john@example.com"],
      "userPassword": ["secret123"]
    }
  }'

# Search for users
curl "http://localhost:8080/api/v1/search?baseDN=ou=users,dc=example,dc=com&scope=one" \
  -H "Authorization: Bearer $TOKEN"

# Update user email
curl -X PATCH "http://localhost:8080/api/v1/entries/cn%3Djohn%2Cou%3Dusers%2Cdc%3Dexample%2Cdc%3Dcom" \
  -H "Authorization: Bearer $TOKEN" \
  -H "Content-Type: application/json" \
  -d '{
    "changes": [
      {"operation": "replace", "attribute": "mail", "values": ["john.doe@example.com"]}
    ]
  }'

# Delete user
curl -X DELETE "http://localhost:8080/api/v1/entries/cn%3Djohn%2Cou%3Dusers%2Cdc%3Dexample%2Cdc%3Dcom" \
  -H "Authorization: Bearer $TOKEN"
```

### Example 2: Bulk Import Users

```bash
curl -X POST http://localhost:8080/api/v1/bulk \
  -H "Authorization: Bearer $TOKEN" \
  -H "Content-Type: application/json" \
  -d '{
    "stopOnError": false,
    "operations": [
      {
        "operation": "add",
        "dn": "cn=alice,ou=users,dc=example,dc=com",
        "attributes": {
          "objectClass": ["person", "inetOrgPerson"],
          "cn": ["alice"],
          "sn": ["Anderson"],
          "mail": ["alice@example.com"]
        }
      },
      {
        "operation": "add",
        "dn": "cn=bob,ou=users,dc=example,dc=com",
        "attributes": {
          "objectClass": ["person", "inetOrgPerson"],
          "cn": ["bob"],
          "sn": ["Brown"],
          "mail": ["bob@example.com"]
        }
      },
      {
        "operation": "add",
        "dn": "cn=charlie,ou=users,dc=example,dc=com",
        "attributes": {
          "objectClass": ["person", "inetOrgPerson"],
          "cn": ["charlie"],
          "sn": ["Clark"],
          "mail": ["charlie@example.com"]
        }
      }
    ]
  }'
```

### Example 3: Paginated Search

```bash
# Get first page (10 entries)
curl "http://localhost:8080/api/v1/search?baseDN=dc=example,dc=com&limit=10&offset=0" \
  -H "Authorization: Bearer $TOKEN"

# Get second page
curl "http://localhost:8080/api/v1/search?baseDN=dc=example,dc=com&limit=10&offset=10" \
  -H "Authorization: Bearer $TOKEN"

# Get third page
curl "http://localhost:8080/api/v1/search?baseDN=dc=example,dc=com&limit=10&offset=20" \
  -H "Authorization: Bearer $TOKEN"
```

### Example 4: Move User Between OUs

```bash
# Move user from users to managers
curl -X POST "http://localhost:8080/api/v1/entries/cn%3Djohn%2Cou%3Dusers%2Cdc%3Dexample%2Cdc%3Dcom/move" \
  -H "Authorization: Bearer $TOKEN" \
  -H "Content-Type: application/json" \
  -d '{
    "newRDN": "cn=john",
    "newSuperior": "ou=managers,dc=example,dc=com"
  }'
```

### Example 5: Verify User Password

```bash
# Compare the plain password. A wrong value counts as a failed login.
curl -X POST http://localhost:8080/api/v1/compare \
  -H "Authorization: Bearer $TOKEN" \
  -H "Content-Type: application/json" \
  -d '{
    "dn": "cn=john,ou=users,dc=example,dc=com",
    "attribute": "userPassword",
    "value": "secret123"
  }'
```

---

## API Reference Summary

| Method | Endpoint                           | Description                    | Auth Required |
|--------|------------------------------------|--------------------------------|---------------|
| GET    | `/api/v1/health`                   | Health check                   | No            |
| GET    | `/api/v1/stats`                    | Server statistics              | Yes           |
| GET    | `/api/v1/activities`               | Recent activity log            | Admin         |
| POST   | `/api/v1/auth/bind`                | Authenticate and get JWT       | No            |
| GET    | `/api/v1/auth/whoami`              | Get the DN of the session      | Yes           |
| GET    | `/api/v1/config/public`            | Get public config (baseDN)     | No            |
| GET    | `/api/v1/entries/{dn}`             | Get single entry               | Yes           |
| GET    | `/api/v1/search`                   | Search entries with pagination | Yes           |
| GET    | `/api/v1/search/stream`            | Stream search results (NDJSON) | Yes           |
| POST   | `/api/v1/entries`                  | Create new entry               | Yes           |
| PATCH  | `/api/v1/entries/{dn}`             | Modify entry                   | Yes           |
| DELETE | `/api/v1/entries/{dn}`             | Delete entry                   | Yes           |
| POST   | `/api/v1/entries/{dn}/move`        | Rename/move entry              | Yes           |
| POST   | `/api/v1/entries/{dn}/disable`     | Disable user account           | Yes           |
| POST   | `/api/v1/entries/{dn}/enable`      | Enable user account            | Yes           |
| POST   | `/api/v1/entries/{dn}/unlock`      | Unlock locked account          | Yes           |
| GET    | `/api/v1/entries/{dn}/lock-status` | Get account lock status        | Yes           |
| POST   | `/api/v1/lock-status`              | Get many lock statuses         | Yes           |
| POST   | `/api/v1/compare`                  | Compare attribute value        | Yes           |
| POST   | `/api/v1/bulk`                     | Bulk operations                | Yes           |
| GET    | `/api/v1/acl`                      | Get ACL configuration          | Admin         |
| GET    | `/api/v1/acl/rules`                | List ACL rules                 | Admin         |
| GET    | `/api/v1/acl/rules/{index}`        | Get single ACL rule            | Admin         |
| POST   | `/api/v1/acl/rules`                | Add ACL rule                   | Admin         |
| PUT    | `/api/v1/acl/rules/{index}`        | Update ACL rule                | Admin         |
| DELETE | `/api/v1/acl/rules/{index}`        | Delete ACL rule                | Admin         |
| PUT    | `/api/v1/acl/default`              | Set default ACL policy         | Admin         |
| POST   | `/api/v1/acl/reload`               | Reload ACL from file           | Admin         |
| POST   | `/api/v1/acl/save`                 | Save ACL to file               | Admin         |
| POST   | `/api/v1/acl/validate`             | Validate ACL configuration     | Admin         |
| GET    | `/api/v1/schema`                   | Get the own definitions        | Admin         |
| POST   | `/api/v1/schema/attributes`        | Add an attribute               | Admin         |
| DELETE | `/api/v1/schema/{oid}`             | Remove a definition            | Admin         |
| GET    | `/api/v1/config`                   | Get full configuration         | Admin         |
| GET    | `/api/v1/config/{section}`         | Get config section             | Admin         |
| PATCH  | `/api/v1/config/{section}`         | Update config section          | Admin         |
| POST   | `/api/v1/config/reload`            | Reload config from file        | Admin         |
| POST   | `/api/v1/config/save`              | Save config to file            | Admin         |
| POST   | `/api/v1/config/validate`          | Validate configuration         | Admin         |
| GET    | `/api/v1/logs`                     | Query logs with filtering      | Admin         |
| GET    | `/api/v1/logs/export`              | Export logs (json/csv/ndjson)  | Admin         |
