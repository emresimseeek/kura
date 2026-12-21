# Security

## Reporting a vulnerability

Please do not open a public issue. Use "Report a vulnerability" on the
repository's Security tab, which opens a private report to the maintainers.

Include the version, the database (SQLite or PostgreSQL), the steps to
reproduce and what an attacker gains. Use made-up data and remove tokens, keys
and passwords.

## Supported versions

Fixes go into the latest release. Update before reporting if you can.

## Running Kura safely

- Serve it over HTTPS, and set `KURA_BASE_URL` to that address.
- Set `KURA_TRUST_PROXY=true` only behind a reverse proxy that overwrites
  `X-Forwarded-For`.
- Create the first account right after starting. It becomes the administrator.
- Give API keys only the scopes and projects they need.
- Protect the data folder and backups. They hold your content and the key that
  encrypts two-factor secrets.
- Treat issue and page text as untrusted input to any agent that reads it. See
  [docs/agents.md](docs/agents.md).
