<h1 align="center">
  <picture>
    <source media="(prefers-color-scheme: dark)" srcset="docs/images/logo-dark.svg">
    <img alt="Kura" src="docs/images/logo-light.svg" height="75">
  </picture>
</h1>

<p align="center"><strong>A self-hosted issue tracker and wiki that people and agents work in together.</strong></p>

<p align="center">
  <a href="https://github.com/emresimseeek/kura/releases"><img alt="Latest release" src="https://img.shields.io/github/v/release/emresimseeek/kura"></a>
  <a href="https://github.com/emresimseeek/kura/actions/workflows/ci.yml"><img alt="CI" src="https://github.com/emresimseeek/kura/actions/workflows/ci.yml/badge.svg?branch=main"></a>
  <a href="LICENSE"><img alt="License: MIT" src="https://img.shields.io/badge/license-MIT-blue"></a>
  <img alt="Go 1.27" src="https://img.shields.io/badge/go-1.27-00ADD8">
</p>

<p align="center">
  <a href="#overview">Overview</a> ·
  <a href="#highlights">Highlights</a> ·
  <a href="#quickstart">Quickstart</a> ·
  <a href="#configuration">Configuration</a> ·
  <a href="#standards">Standards</a> ·
  <a href="#agents-and-mcp">Agents and MCP</a> ·
  <a href="#development">Development</a> ·
  <a href="#community">Community</a> ·
  <a href="#license">License</a>
</p>

![The board of a project in Kura, in the dark theme](docs/images/board.png)

## Overview

Kura is an open source issue tracker and wiki in one program, with boards,
backlog, sprints, epics and nested pages. It runs as a single binary or
container and stores data in SQLite or PostgreSQL. People use it in the browser,
and programs and agents use the same data through a REST API and an MCP server.
An agent is a program, usually an AI assistant, with an account of its own. MCP
(Model Context Protocol) is the standard way for such a program to use another
one.

### What Kura does not do

If you need one of these, another tool will serve you better today:

- No integrations with third-party services (chat, source hosting and so on).
  There are webhooks and an API to build your own.
- No plugins.
- No mobile app.
- No simultaneous editing of one page by several people.
- No importer for other products' formats; issues can be imported from CSV.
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
- Sprints with burndown and velocity reports, releases and custom fields.
- Optional [standards](#standards) for what a complete issue or page has.
- Right-click menus and keyboard shortcuts for issues; press `?` for the list.
- Members and API keys can be limited to chosen projects.
- A project can be [public and read-only](docs/install.md#public-projects).
- [Export and import](docs/install.md#import-and-export), and a
  [calendar feed](docs/install.md#calendar-feed) of due dates.
- English and Turkish interface.
- Small: one file of about 33 MB, and 18 MB of memory when idle with 1,000 issues
  ([measurements](docs/install.md#sizing)).

![A wiki page in Kura with the page tree, live links to issues and a code block](docs/images/wiki.png)

## Quickstart

### Docker

Download [compose.yaml](compose.yaml) into an empty folder, then:

```sh
docker compose up -d
```

Open http://localhost:8080 and create the first account. It becomes the
administrator. Sign-up is then closed: others join by
[invitation](docs/install.md#invitations) unless the administrator opens it.

The port is open to this machine only. To let others in, put a
[reverse proxy](docs/install.md#reverse-proxy) with HTTPS in front.

### Binary

Download the archive for your system and `SHA256SUMS` from
[Releases](https://github.com/emresimseeek/kura/releases). The names are
`kura_VERSION_SYSTEM_CPU`, with `linux`, `macos` or `windows`, and `amd64` (most
PCs) or `arm64` (Apple silicon, most ARM boards). Check and unpack it (replace
the version and system):

```sh
sha256sum --ignore-missing -c SHA256SUMS      # macOS: shasum -a 256 --ignore-missing -c SHA256SUMS
tar -xzf kura_1.0.0_linux_amd64.tar.gz
./kura serve
```

Open http://127.0.0.1:8080. Data is written to `./data`, in the folder you start
it from. On Windows, unzip the archive and run `kura.exe serve`. The programs are
not signed: if macOS refuses to start one that you downloaded with a browser and
whose checksum matched, run `xattr -d com.apple.quarantine kura`.

### Source

With Git, Make, Go (the version in `go.mod`), Node.js 26.15 or newer and pnpm 12
installed:

```sh
git clone https://github.com/emresimseeek/kura.git
cd kura
make build
./bin/kura serve
```

To build the container image instead, uncomment `build: .` in the `compose.yaml`
of the clone and run `docker compose up -d --build`.

### Backup and update

```sh
# one archive with the database and files
docker compose exec kura /usr/local/bin/kura backup /data/kura-backup.tar.gz
docker compose cp kura:/data/kura-backup.tar.gz .

# the secret key is not in the archive; keep it in another safe place
# (not needed if you set KURA_SECRET_KEY)
docker compose cp kura:/data/secret.key .

# update: first set KURA_VERSION in .env to the new version
docker compose pull && docker compose up -d
```

With a binary, run `./kura backup kura-backup.tar.gz`, and to update, stop the
server, replace the binary and start it again. Database changes are applied at
startup and only move forward, so back up first. See
[backups and restore](docs/install.md#backups) and
[upgrading](docs/install.md#upgrading).

## Configuration

The server is set up with environment variables, and all have defaults. With
Compose, put them in a file named `.env` next to `compose.yaml`; only the ones
listed under `environment` there reach the container. Sign-up, sign-in methods
and similar choices are under Settings, Administration.

| Setting | Default | Meaning |
|---|---|---|
| `KURA_ADDR` | `127.0.0.1:8080` (image: `0.0.0.0:8080`) | Listen address |
| `KURA_DATA_DIR` | `./data` (image: `/data`) | Database, files and secret key |
| `KURA_DATABASE_URL` | empty, meaning SQLite in the data folder | `postgres://...` to use [PostgreSQL](docs/install.md#postgresql) |
| `KURA_BASE_URL` | derived from the address (Compose: `http://localhost:8080`) | The address people type into the browser, without a path |
| `KURA_SMTP_URL` | empty, meaning no email | `smtp://user:password@host:587` (STARTTLS) or `smtps://user:password@host:465`, see [email](docs/install.md#email) |
| `KURA_SMTP_FROM` | the SMTP user if it is an address, else `kura@` and the host of `KURA_BASE_URL` | Sender address |
| `KURA_GOOGLE_CLIENT_ID`, `KURA_GOOGLE_CLIENT_SECRET` | empty, meaning no Google sign-in | [Setup](docs/install.md#google-sign-in) |
| `KURA_GITHUB_CLIENT_ID`, `KURA_GITHUB_CLIENT_SECRET` | empty, meaning no GitHub sign-in | [Setup](docs/install.md#github-sign-in) |
| `KURA_SECRET_KEY` | generated in the data folder | 64 hexadecimal characters; encrypts stored secrets |
| `KURA_MAX_UPLOAD_MB` | `25` | Largest file upload, 1 to 2048 |
| `KURA_S3_ENDPOINT`, `KURA_S3_BUCKET` | empty, meaning files are kept in the data folder | URL and bucket of an S3-compatible [object storage](docs/install.md#object-storage) |
| `KURA_S3_ACCESS_KEY_ID`, `KURA_S3_SECRET_ACCESS_KEY` | empty | Access to the bucket, needed with it |
| `KURA_S3_REGION` | empty, meaning the storage is asked | Region of the bucket |
| `KURA_S3_PREFIX` | empty | Path inside the bucket, such as `kura` |
| `KURA_S3_PATH_STYLE` | empty, meaning by the endpoint | `true` for `https://host/bucket`, `false` for `https://bucket.host` |
| `KURA_TRUST_PROXY` | `false` | `true` behind a [reverse proxy](docs/install.md#reverse-proxy) that sets `X-Forwarded-For` |
| `KURA_ALLOW_PRIVATE_WEBHOOKS` | `false` | `true` to allow webhooks to local addresses and plain HTTP |
| `KURA_BACKUP_DIR` | empty, meaning none | Folder for a [nightly backup](docs/install.md#nightly-backups) |
| `KURA_BACKUP_KEEP` | `7` | How many nightly backups to keep in each place |
| `KURA_BACKUP_S3_ENDPOINT`, `KURA_BACKUP_S3_BUCKET` | empty, meaning none | URL and private bucket of an S3-compatible storage for [nightly backups](docs/install.md#backups-in-a-bucket), besides or instead of the folder |
| `KURA_BACKUP_S3_ACCESS_KEY_ID`, `KURA_BACKUP_S3_SECRET_ACCESS_KEY` | empty | Access to that bucket, needed with it |
| `KURA_BACKUP_S3_REGION`, `KURA_BACKUP_S3_PREFIX`, `KURA_BACKUP_S3_PATH_STYLE` | empty | Same meaning as the `KURA_S3_` settings |
| `KURA_VERSION` | `1.0.0` | Compose only: the version to run |

## Standards

Standards are optional and off by default. Without them, any issue can take any
status, and nothing is checked or marked.

A standard says what an issue of one type needs: headings with a text of their
own, such as "Steps to reproduce", and fields, such as the priority. Page
templates can require headings in the same way. A workspace has them under
Settings, Workspace, Standards; a project can follow it, replace the standard of
a type or go its own way with the switch.

- With standards on, an issue must be complete to leave the backlog or to go to
  an agent, and a page to be published. This holds in the app, the API and MCP.
  The app asks for what is missing and then makes the change.
- Turning them on changes no status. What is incomplete is marked and needs
  completing at its next status change. Turning them off removes the marks.
- While they are off, nothing is asked for, and new issues start empty.

## Agents and MCP

### Connect an MCP client

The MCP server is served over streamable HTTP at `/mcp` on the same address as
the web app. A client that only starts local programs can run
[`kura mcp`](docs/agents.md#mcp) instead.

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

## Development

`make dev` runs the server and web app with hot reload, `make test` runs the
tests and `make lint` the other checks. See [CONTRIBUTING.md](CONTRIBUTING.md) and the
[API contract](docs/api.md), also served at `/api/openapi.json`.

## Community

- Bugs and ideas: [issues](https://github.com/emresimseeek/kura/issues)
- [Contributing](CONTRIBUTING.md)
- [Security](SECURITY.md), for private vulnerability reports
- [Changelog](CHANGELOG.md)
- [Installation](docs/install.md) and [agents](docs/agents.md) guides

## License

[MIT](LICENSE).
