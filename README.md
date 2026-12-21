<h1 align="center">Kura</h1>

<p align="center"><strong>A self-hosted issue tracker and wiki that people and agents work in together.</strong></p>

<p align="center">
  <a href="LICENSE"><img alt="License: MIT" src="https://img.shields.io/badge/license-MIT-blue"></a>
  <img alt="Go 1.27" src="https://img.shields.io/badge/go-1.27-00ADD8">
</p>

<p align="center">
  <a href="#overview">Overview</a> ·
  <a href="#highlights">Highlights</a> ·
  <a href="#quickstart">Quickstart</a> ·
  <a href="#configuration">Configuration</a> ·
  <a href="#agents-and-mcp">Agents and MCP</a> ·
  <a href="#importing-from-source">Importing from source</a> ·
  <a href="#development">Development</a>
</p>

![The Kura board](docs/images/board.png)

## Overview

Kura is an open source issue tracker and wiki in one program, with boards,
backlog, sprints, epics and nested pages. It runs as a single binary or
container and stores data in SQLite or PostgreSQL. People use it in the browser,
and programs and agents use the same data through a REST API and an MCP server.

### What Kura does not do

If you need one of these, another tool will serve you better today:

- No integrations with third-party services (chat, source hosting and so on).
  There are webhooks and an API to build your own.
- No plugins.
- No mobile app.
- No simultaneous editing of one page by several people.
- No SAML or generic single sign-on; only Google and GitHub besides passwords.
- No running several instances against one database, so no high availability.
- No hosted service and no billing: you run it yourself.

Kura is also new. Expect fewer features and less battle testing than in
long-established trackers, and keep backups.

## Highlights

- Board, list, backlog, calendar and timeline views with one filter model.
- Project and workspace wikis whose pages link to issues and back.
- One search over issues, pages and comments.
- Agents have their own accounts and keys, and history names them.
- Assigning an issue to an agent can start work on your computer.
- English and Turkish interface.

## Quickstart

### Docker

Download [compose.yaml](compose.yaml) into an empty folder, then:

```sh
docker compose up -d
```

Open http://localhost:8080 and create the first account. It becomes the
administrator; everyone else joins by invitation.

The port is open to this machine only. To let others in, put a
[reverse proxy](docs/install.md#reverse-proxy) with HTTPS in front.

### Binary

Download the archive for your system and `SHA256SUMS` from
[Releases](https://github.com/emresimseeek/kura/releases). Check and unpack it
(replace the version and system):

```sh
sha256sum --ignore-missing -c SHA256SUMS      # macOS: shasum -a 256 --ignore-missing -c SHA256SUMS
tar -xzf kura_0.1.0_linux_amd64.tar.gz
./kura serve
```

Open http://127.0.0.1:8080. Data is written to `./data`. On Windows, unzip the
archive and run `kura.exe serve`.

### Source

With Go, Node.js 26 and pnpm 12 installed:

```sh
git clone https://github.com/emresimseeek/kura.git
cd kura
make build
./bin/kura serve
```

To build the container image instead, uncomment `build: .` in `compose.yaml` and
run `docker compose up -d --build`.

### Backup and update

```sh
# one archive with the database and files
docker compose exec kura /usr/local/bin/kura backup /data/kura-backup.tar.gz
docker compose cp kura:/data/kura-backup.tar.gz .

# update
docker compose pull && docker compose up -d
```

With a binary, run `./kura backup kura-backup.tar.gz`, and to update, stop the
server, replace the binary and start it again. Database changes are applied at
startup and only move forward, so back up first. Details and restoring:
[docs/install.md](docs/install.md#backups).

## Configuration

Everything is set with environment variables, and all have defaults. With
Compose, put them in a file named `.env` next to `compose.yaml`.

| Setting | Default | Meaning |
|---|---|---|
| `KURA_ADDR` | `127.0.0.1:8080` (image: `0.0.0.0:8080`) | Listen address |
| `KURA_DATA_DIR` | `./data` (image: `/data`) | Database, files and secret key |
| `KURA_DATABASE_URL` | empty, meaning SQLite in the data folder | `postgres://...` to use PostgreSQL |
| `KURA_BASE_URL` | derived from the address (Compose: `http://localhost:8080`) | The address people type into the browser |
| `KURA_SMTP_URL` | empty, meaning no email | `smtp://user:password@host:587` or `smtps://user:password@host:465` |
| `KURA_SMTP_FROM` | empty | Sender address, needed for email |
| `KURA_GOOGLE_CLIENT_ID`, `KURA_GOOGLE_CLIENT_SECRET` | empty, meaning no Google sign-in | [Setup](docs/install.md#google-sign-in) |
| `KURA_GITHUB_CLIENT_ID`, `KURA_GITHUB_CLIENT_SECRET` | empty, meaning no GitHub sign-in | [Setup](docs/install.md#github-sign-in) |
| `KURA_SECRET_KEY` | generated in the data folder | 64 hexadecimal characters; encrypts stored secrets |
| `KURA_MAX_UPLOAD_MB` | `25` | Largest file upload, 1 to 2048 |
| `KURA_TRUST_PROXY` | `false` | `true` behind a reverse proxy that sets `X-Forwarded-For` |
| `KURA_ALLOW_PRIVATE_WEBHOOKS` | `false` | `true` to allow webhooks to local addresses and plain HTTP |

## Agents and MCP

### Connect an MCP client

1. Create an API key under Settings, Account, API keys. For an agent with its
   own name in the history, create the key for an [agent user](docs/agents.md).
2. Add the server to your MCP client. The exact file differs between clients:

```json
{
  "mcpServers": {
    "kura": {
      "type": "http",
      "url": "https://kura.example.com/mcp",
      "headers": { "Authorization": "Bearer kura_REPLACE_ME" }
    }
  }
}
```

### Start work from an assigned issue

Assigning an issue to an agent can send a signed webhook to a tool on your
computer that starts the work. The agent reads the issue over MCP and reports
back with comments and status changes.

```text
issue assigned to agent -> signed webhook -> task on your computer -> agent
        ^                                                              |
        +--------------- status and comments over MCP -----------------+
```

An administrator adds the receiver's URL under Administration, Webhooks, and
copies the signing secret into the receiver.
[docs/agents.md](docs/agents.md) has the steps and the security notes.

## Importing from source

`kura import source` copies an existing source installation into an empty Kura
database. See [docs/install.md](docs/install.md#import-from-source).

## Development

`make dev` runs the server and web app with hot reload, `make test` and
`make lint` run the checks. See [CONTRIBUTING.md](CONTRIBUTING.md) and the
[API contract](docs/api.md), also served at `/api/openapi.json`.

## Community

- Bugs and ideas: [issues](https://github.com/emresimseeek/kura/issues)
- [Contributing](CONTRIBUTING.md)
- [Security](SECURITY.md), for private vulnerability reports
- [Changelog](CHANGELOG.md)
- [Installation](docs/install.md) and [agents](docs/agents.md) guides

## License

[MIT](LICENSE).

## Trademarks

source, Google and GitHub are trademarks of their respective owners. They are
named only to say what Kura imports from or works with. Kura is not affiliated
with or endorsed by any of them.
