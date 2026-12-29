# Oba Web Admin Panel

Web-based administration panel for Oba LDAP Server built with React, Vite, and Tailwind CSS.

## Features

- Dashboard with server, storage, security and cluster state (refreshes every 5 seconds)
- Users and groups: add, edit, move and delete, set a password, disable or unlock an account
- Contact, work, address, photo and Linux account (RFC 2307) of a user, with the manager chosen from the users and the department from the groups
- Organization chart from the managers of the users, with their photos
- Directory entries: browse, search, compare and edit, also many at once
- ACL rules, own schema attributes and settings
- Logs of all servers, with filters and export

## Development

```bash
# Install dependencies
npm install

# Start development server
npm run dev

# Build for production
npm run build

# Run linter
npm run lint
```

## Docker

When running via Docker Compose, the web panel is available at `http://localhost:3000`.

```bash
# Standalone mode
docker compose up -d

# Cluster mode
docker compose -f docker-compose.cluster.yml up -d
```

## Configuration

The web panel connects to the Oba REST API. In Docker, this is configured via nginx proxy.

For local development, update `vite.config.js` proxy settings if needed.

## Tech Stack

- React 19
- Vite
- Tailwind CSS
- Lucide React (icons)
- Atkinson Hyperlegible fonts (SIL Open Font License, texts in `public/fonts/`)
