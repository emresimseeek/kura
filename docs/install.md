# Installation

All settings are in [configuration](configuration.md).

## Docker

Download [compose.yaml](../compose.yaml) into an empty folder, then:

```sh
docker compose up -d
```

Open http://localhost:8080 and create the first account. It becomes the
administrator. Sign-up is then closed: others join by [invitation](#invitations)
unless the administrator opens it.

The port is open to this machine only. To let others in, put a
[reverse proxy](#reverse-proxy) with HTTPS in front.

## Binary

Download the archive for your system, `SHA256SUMS` and `SHA256SUMS.sig` from
[Releases](https://github.com/emresimseeek/kura/releases). The names are
`kura_VERSION_SYSTEM_CPU`, with `linux`, `macos` or `windows`, and `amd64` (most
PCs) or `arm64` (Apple silicon, most ARM boards). Check and unpack it (replace
the version and system):

```sh
sha256sum --ignore-missing -c SHA256SUMS      # macOS: shasum -a 256 --ignore-missing -c SHA256SUMS
tar -xzf kura_2.7.1_linux_amd64.tar.gz
./kura serve
```

To verify `SHA256SUMS.sig` against the Ed25519 public key in
`internal/update/keys.go` from a clone of the repository:

```sh
go run ./internal/update/sign verify --compiled --version 2.7.1 \
  --sums SHA256SUMS --sig SHA256SUMS.sig
```

Or with `openssl` (building the exact signed message that binds the version to
`SHA256SUMS`, using the DER SubjectPublicKeyInfo prefix `302a300506032b6570032100`
before the 32-byte public key hex from `internal/update/keys.go`):

```sh
version=2.7.1
pub_hex=PUBLIC_KEY_HEX_FROM_KEYS_GO
size=$(wc -c < SHA256SUMS | tr -d ' ')
{
  printf 'kura-release-v1\nversion=%s\nsha256sums-bytes=%s\n\n' "$version" "$size"
  cat SHA256SUMS
} > SHA256SUMS.msg
printf '302a300506032b6570032100%s' "$pub_hex" | xxd -r -p \
  | openssl pkey -pubin -inform DER -out pub.pem
openssl pkeyutl -verify -pubin -inkey pub.pem -rawin \
  -in SHA256SUMS.msg -sigfile SHA256SUMS.sig
```

The release workflow creates `SHA256SUMS.sig` using the `UPDATE_SIGNING_KEY`
secret in the `release` GitHub environment. It protects against exchanged
release files and bad downloads or mirrors, not against someone who controls the
GitHub repository, its workflow or that secret.

Open http://127.0.0.1:8080. Data is written to `./data`, in the folder you start
it from. On Windows, unzip the archive and run `kura.exe serve`. The programs are
not notarized with an Apple Developer ID: if macOS refuses to start one that you
downloaded with a browser and whose checksum matched, run
`xattr -d com.apple.quarantine kura`. Files fetched by `kura update` itself do
not receive the quarantine attribute, and Go's linker embeds an ad-hoc code
signature in `darwin/arm64` builds so Apple silicon runs them as built.

## Source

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

## Reverse proxy

A reverse proxy is a web server that receives the requests and passes them on.
Kura serves plain HTTP, so run a proxy on the same machine to add HTTPS. Then
tell Kura its public address and that the proxy can be trusted for client
addresses:

```sh
KURA_BASE_URL=https://kura.example.com
KURA_TRUST_PROXY=true
```

With Compose, put these lines in `.env` and run `docker compose up -d`.

Set `KURA_TRUST_PROXY=true` only if every request comes through the proxy and
the proxy sets `X-Forwarded-For` or appends to it. Kura takes the last address
in the header. If clients can reach Kura directly, they can fake their address
and get around sign-in rate limits.

The two examples are for a proxy installed on the machine itself. A proxy in a
container cannot reach `127.0.0.1:8080` of the machine; give it the address under
which its network reaches Kura.

Runners have to be 2.7.1 or newer and push their work through Kura, so a proxy
has to let a request of up to 2 GB through, as large as GitHub takes a push (with
nginx `client_max_body_size 2g;`, while a CDN may allow less: Cloudflare 100 MB
on its Free and Pro plans).

### Caddy

Caddy gets a certificate, passes WebSocket connections and by default ignores an
`X-Forwarded-For` sent by an untrusted client.

```caddy
kura.example.com {
    reverse_proxy 127.0.0.1:8080 {
        lb_try_duration 30s
        fail_duration 1s
        health_uri /api/v1/instance
        health_interval 5s
    }
}
```

With these four lines requests wait while Kura restarts during an update instead
of failing; this needs Caddy 2.11.4 or newer. A five-second health interval
keeps repeated checks off the database while `lb_try_duration 30s` covers
restarts. Keep `lb_retry_match` unset: Caddy retries requests (including writes)
when connecting to Kura fails before anything is sent, but once connected it
only retries `GET` requests, so a write is never sent a second time after Kura
has received it.

### nginx

Live updates use a WebSocket at `/api/v1/live`, which needs the `Upgrade`
headers. Get the certificate first; the example does not do that.

```nginx
map $http_upgrade $connection_upgrade {
    default upgrade;
    ''      close;
}

server {
    listen 443 ssl;
    server_name kura.example.com;
    ssl_certificate     /etc/letsencrypt/live/kura.example.com/fullchain.pem;
    ssl_certificate_key /etc/letsencrypt/live/kura.example.com/privkey.pem;

    client_max_body_size 2g;     # a push of a runner; Kura limits every request itself

    location / {
        proxy_pass http://127.0.0.1:8080;
        proxy_http_version 1.1;
        proxy_set_header Host              $host;
        proxy_set_header X-Forwarded-For   $remote_addr;
        proxy_set_header X-Forwarded-Proto $scheme;
        proxy_set_header Upgrade           $http_upgrade;
        proxy_set_header Connection        $connection_upgrade;
        proxy_read_timeout 1h;
    }
}
```

## Email

Email is optional. It is used for invitations, address verification, password
links and notifications. Set:

```sh
KURA_SMTP_URL=smtp://user:password@mail.example.com:587
KURA_SMTP_FROM=kura@example.com
```

- `smtp://` needs a server that offers STARTTLS; only a server on `localhost`
  may do without. `smtps://` uses TLS from the start, usually on port 465.
- In the user name and password, write `@` as `%40`, `:` as `%3A`, `/` as `%2F`
  and `#` as `%23`.
- To check the settings, sign in as the administrator and press "Send test email"
  under Settings, Administration, System.
- Messages include both an HTML part and a plain-text part, with the logos
  attached inline so nothing is loaded from outside.

## PostgreSQL

SQLite needs no setup. To use PostgreSQL instead, it is simplest to choose it
before adding data: changing `KURA_DATABASE_URL` alone does not move anything.
To move later, make a [backup](#backups) and restore it with the new setting.
CI runs against PostgreSQL 18.

With Compose, uncomment the blocks marked "PostgreSQL" in `compose.yaml`
(replacing the first `KURA_DATABASE_URL` line), then:

```sh
echo "POSTGRES_PASSWORD=$(openssl rand -hex 24)" >> .env
docker compose up -d
```

With your own server, create a user and a database that it owns. In `psql`:

```sql
CREATE ROLE kura LOGIN PASSWORD 'PASSWORD';
CREATE DATABASE kura OWNER kura;
```

Then start Kura with its address:

```sh
KURA_DATABASE_URL='postgres://kura:PASSWORD@db.example.com:5432/kura?sslmode=verify-full' ./kura serve
```

Uploaded files stay in the data folder even with PostgreSQL, unless you set up
an object storage.

## Object storage

Attachments, images and avatars are kept in the data folder, which needs no
setup. They can be kept in a bucket of any S3-compatible storage instead. Create
a private bucket and an access key that may list the bucket and read, write and
delete its objects, then set:

```sh
KURA_S3_ENDPOINT=https://s3.example.com
KURA_S3_BUCKET=team-files
KURA_S3_PREFIX=kura
KURA_S3_ACCESS_KEY_ID=...
KURA_S3_SECRET_ACCESS_KEY=...
```

- `KURA_S3_REGION` is needed when the storage does not tell the region itself or
  the key may not ask for it.
- `KURA_S3_PATH_STYLE` is needed only when the storage expects the other form of
  address: `true` for `https://host/bucket`, `false` for `https://bucket.host`.
- The endpoint may start with `http://` for a storage in a private network. The
  content is then not encrypted on its way.
- Give every installation a bucket or a prefix of its own. The regular cleaning
  removes files that its database does not know, also those of another Kura.
- At start, Kura writes, reads, lists and deletes a small object, and stops with
  a message when that fails.
- Downloads still go through Kura, which checks the permission. Keep the bucket
  private.
- The database and the secret key stay where they are, and uploads pass through
  the data folder for a moment, so keep some space free there.

To move existing files, set the variables and run the command below. It checks
the hash of every file it copies, deletes nothing at the source and can be
repeated; files that are there already with the same size are skipped.

```sh
# binary, with the server still running on the old settings
./kura files copy --to s3
# restart the server with the new settings, then copy what was uploaded meanwhile
./kura files copy --to s3

# Compose, with the variables in .env
docker compose run --rm kura files copy --to s3
docker compose up -d
docker compose run --rm kura files copy --to s3
```

To go back, stop the server, run `kura files copy --to disk`, remove the
`KURA_S3_` variables and start it again.

## Sizing

The binary has about 34 MB. The container image is a download of about 15 MB and
takes 55 MB on the disk. Its memory, as `docker stats` shows it, with SQLite:

| Issues | Idle for one minute | 10 clients at once | One minute later |
|---|---|---|---|
| 1,000 | 28 MB | up to 52 MB | 48 MB |
| 10,000 | 47 MB | up to 113 MB | 76 MB |

A client loaded whole boards and lists, searched, opened, changed and moved issues,
with a pause of 0.1 seconds on average, for 40 seconds. Unused memory goes back
to the system over the following minutes. By default, `kura serve` moves Go's
soft memory limit after each garbage collection to
`max(30 MiB, non-heap runtime memory + 1.6 * live heap)`; set `GOMEMLIMIT` or
`GOGC` to override it.

Times until the whole answer has arrived, median of 21 requests one after
another, in milliseconds:

| Request | 1,000 issues, SQLite | 10,000 issues, SQLite | 10,000 issues, PostgreSQL |
|---|---|---|---|
| Board with all issues, at most 5,000 | 4.3 | 37 | 74 |
| First 200 issues of a list | 3.4 | 4.6 | 16 |
| The same by last change | 3.4 | 7.8 | 12 |
| Search | 3.5 | 26 | 35 |
| Open an issue | 1.0 | 1.0 | 5.8 |
| Create an issue | 1.5 | 1.5 | 11 |
| Change an issue | 1.6 | 1.6 | 9.4 |

Issues were spread over three projects. Measured in December 2026 on an Apple M4 with
other work running: Kura on macOS, PostgreSQL 18 in a container on the same
machine, no network or proxy in between. The memory was measured with the arm64
image. Smaller machines take longer. In Chromium without a window, the board
with 1,000 issues scrolled at 59 frames a second.

Boards and lists show the first 5,000 issues that match and say so when there are
more. With 10,000 issues, a change of 500 at once takes 0.4 seconds with
SQLite and 3 with PostgreSQL, and deleting the
project 1 to 2 seconds.

What else to know:

- One Kura instance per database, or two briefly side by side during a
  change-over on PostgreSQL only. It cannot be spread over several machines.
- Keep the SQLite data folder on a local disk. SQLite's write-ahead log does not
  work over a network file system.
- With PostgreSQL, Kura opens at most 10 connections.
- Disk holds the database, uploaded files (identical files are stored once),
  nightly backups and the database copies made before upgrades. Each backup is
  a full one.
- A backup also needs temporary room next to its target for a copy of the
  database and the new archive. A backup that goes only to a bucket needs room
  in the data folder for the copy of the database. Reading a backup back needs
  room in the data folder too (for PostgreSQL, for the unpacked dump, a
  temporary SQLite database, and its temporary files, plus 64 MiB free).
- Uploads are limited to `KURA_MAX_UPLOAD_MB` each.
- The container writes only to `/data`, so it also runs with a read-only root
  filesystem (`read_only: true` in Compose).
- When it is stopped, Kura answers open polls and live connections at once with
  an empty result or close message without taking new work, and finishes other
  requests that are running for at most 15 seconds.

Settings, Administration, System shows memory in use, database size, free disk
space, the last backup and what reading it back found.

## Backups

`kura backup` writes the database and files into one archive, on both databases.
The server can keep running. Files in an object storage are included, so each
backup, the nightly one too, downloads all of them.

```sh
# binary, run with the same KURA_* settings as the server
./kura backup /srv/backups/kura-$(date +%F).tar.gz

# Compose
docker compose exec kura /usr/local/bin/kura backup /data/kura-backup.tar.gz
docker compose cp kura:/data/kura-backup.tar.gz ./kura-$(date +%F).tar.gz
```

The archive is **not encrypted**. It holds all issues, pages, files and email
addresses, so keep it where only administrators can read it.

The secret key is **not** in the archive. Keep `secret.key` from the data folder
(with Compose: `docker compose cp kura:/data/secret.key .`), or your
`KURA_SECRET_KEY`, in another safe place. Keep copies on another machine, and
test a restore now and then.

### Nightly backups

With `KURA_BACKUP_DIR` set, the server writes `kura-nightly-YYYY-MM-DD.tar.gz`
there once a day after 03:00 server time and keeps the last `KURA_BACKUP_KEEP`
(7 by default). With Compose, set them in `.env`:

```sh
KURA_BACKUP_DIR=/data/backups
KURA_BACKUP_KEEP=7
```

A folder inside the data volume does not protect against losing that disk. Copy
the files elsewhere, or let Kura send them to a bucket.

### Checks

After each nightly backup Kura reads the archive back, in the folder and in the
bucket, and shows the result under Settings, Administration, System:

- the archive is complete and its checksum is right,
- every file that the database lists is there and unchanged,
- SQLite: the database opens, passes the integrity check of SQLite, and no row
  refers to a missing one,
- PostgreSQL: the dump is complete, each table has as many rows as the
  database counted when the dump was made, and the dump is loaded into a
  temporary SQLite database in the data folder (migrated to the version in the
  archive) to verify tables, constraints, and references. The temporary folder
  is locked while in use and deleted afterwards, also after a crash.

SQLite cannot check rules that exist only on PostgreSQL:

- strict column types (`BIGINT`, `DOUBLE PRECISION`, `BOOLEAN`) versus SQLite
  dynamic typing, integers outside the 64-bit signed range, and NUL bytes or
  invalid UTF-8 in `TEXT`,
- bytewise `COLLATE "C"` ordering,
- generated columns and PostgreSQL indexes (`search_documents.tsv`, GIN
  indexes, the `search_words.seq` identity sequence, and `ANALYZE`),
- rules or constraints that differ from SQLite's schema.

Only a restore into PostgreSQL proves those.

A check reads the archive as a stream and verifies the database last, after the
download has ended. For a PostgreSQL dump it temporarily needs room in the data
folder for the unpacked dump and the temporary SQLite database (plus 64 MiB
free). When there is not enough room or loading takes longer than 30 minutes,
the check reports `unchecked` with `load` in `skipped` and the reason, never
`good` silently, and does not retry that load every hour for the same archive.
After an update from a version that did not load dumps yet, the old `good` check
without a load is not reported as trouble until the next nightly check or 36
hours after the server started (or after that check), whichever is first.
For a backup in a bucket it downloads the whole archive once a night; when the
same archive (compared by its SHA-256 checksum) already finished checking on
disk, it is not loaded a second time.

When a backup failed, has a fault, could not be checked or is older than 36
hours, every administrator gets one notice in the inbox, and by email when
[email](#email) is set up and their address is confirmed. A second one follows
when the backups are good again. Such problems never delete your last good
backup: the newest archive that was proven by loading its database stays,
whatever `KURA_BACKUP_KEEP` says (or the previous `last_good` archive until a
newer one has been loaded).

Check any archive by hand, with the same settings as the server. The command ends
with an error when something is wrong:

```sh
./kura backup --check /srv/backups/kura-2026-01-31.tar.gz
./kura backup --check --from s3 kura-nightly-2026-01-31.tar.gz
```

### Backups in a bucket

The nightly backup can go to a bucket of any S3-compatible storage, besides the
folder or instead of it. These settings are separate from the `KURA_S3_` ones for
[uploaded files](#object-storage), so the storage can be another one. Create a
**private** bucket, because the archives are not encrypted, and an access key
that may list the bucket and its multipart uploads, and read, write and delete
its objects. Then set:

```sh
KURA_BACKUP_S3_ENDPOINT=https://s3.example.com
KURA_BACKUP_S3_BUCKET=team-backups
KURA_BACKUP_S3_PREFIX=kura
KURA_BACKUP_S3_ACCESS_KEY_ID=...
KURA_BACKUP_S3_SECRET_ACCESS_KEY=...
```

- `KURA_BACKUP_S3_REGION` and `KURA_BACKUP_S3_PATH_STYLE` are needed in the same
  cases as for [uploaded files](#object-storage). With incomplete settings Kura
  does not start and says what is missing.
- Kura does not connect to this bucket at start. Send one backup to check the
  settings: `kura backup --to s3`.
- An archive is sent in parts and appears under its name only when it is
  complete. The rest of a failed upload is removed, at the latest after three
  days.
- `KURA_BACKUP_KEEP` counts in the folder and in the bucket separately. Only
  files named `kura-nightly-YYYY-MM-DD.tar.gz` are ever deleted. In a bucket with
  versioning, a deleted archive stays as an old version until a rule of the
  storage removes it.
- Give every installation a bucket or a prefix of its own.
- When one place fails, the other one still gets its backup. The failed one is
  tried again every hour. Settings, Administration, System shows the last success
  and the last error of each place, and the log has the errors too.

Send, list and restore by hand:

```sh
./kura backup --to s3        # kura-backup-YYYY-MM-DD-HHMMSS.tar.gz, kept until you delete it
./kura backup --list
./kura restore --from s3 kura-nightly-2026-01-31.tar.gz
```

### Restore

`kura restore ARCHIVE` fills an empty installation: a database without accounts.
Use a new data folder (and, with PostgreSQL, a new database) on which the server
has not been started. A SQLite backup can be restored into PostgreSQL and the
other way round. A backup from a newer version of Kura is refused.

Put the old secret key in place first, as `secret.key` in the data folder or as
`KURA_SECRET_KEY`.

```sh
# binary
mkdir -m 700 data && cp /safe/place/secret.key data/
./kura restore kura-backup.tar.gz
./kura serve
```

With Compose, on a new machine, with `kura-backup.tar.gz` and `secret.key` in
the current folder:

```sh
docker compose create
docker run --rm -v kura_data:/data -v "$PWD":/backup:ro alpine sh -c \
  'cp /backup/kura-backup.tar.gz /backup/secret.key /data/ && chown 65532:65532 /data/kura-backup.tar.gz /data/secret.key'
docker compose run --rm kura restore /data/kura-backup.tar.gz
docker compose up -d
```

With the archive in a [bucket](#backups-in-a-bucket), set the
`KURA_BACKUP_S3_` variables, copy only `secret.key` and run
`docker compose run --rm kura restore --from s3 NAME` instead.

Without `secret.key`, leave it out of the commands (or set `KURA_SECRET_KEY` in
`.env`). If the key is lost, add `--new-key` after `restore`: two-factor sign-in
and webhooks are then switched off, and sign-in providers set up on the screen
need their client secrets entered again.

After a restore everybody signs in again, and webhook deliveries and emails that
were waiting are not sent.

A backup also brings back what was withdrawn after it was made: API keys,
invitations, calendar addresses, accounts, roles and old passwords. Withdraw
again what must not work, above all a key that leaked.

### Copy of the data folder

A copy of the stopped data folder is also a complete SQLite backup, secret key
included. With a binary, stop the server and copy the folder; to restore, put it
back. With Compose:

```sh
# copy
docker compose stop kura
docker run --rm -v kura_data:/data:ro -v "$PWD":/backup alpine \
  tar -C /data -czf /backup/kura-data.tar.gz .
docker compose start kura

# restore (replaces everything in the volume)
docker compose stop kura
docker run --rm -v kura_data:/data -v "$PWD":/backup alpine \
  sh -c 'find /data -mindepth 1 -delete && tar -C /data -xzf /backup/kura-data.tar.gz'
docker compose start kura
```

With an object storage, this copy holds no files, so back up the bucket too.
With PostgreSQL, it holds only files and the secret key. Dump the
database at the same time, with Kura stopped:

```sh
docker compose exec -T db pg_dump -U kura -Fc kura > kura-db.dump

# restore
docker compose exec -T db pg_restore -U kura -d kura --clean --if-exists < kura-db.dump
```

## Upgrading

1. Read the [changelog](../CHANGELOG.md).
2. [Back up](#backups), and check that you have the secret key.
3. Compose: set `KURA_VERSION` in `.env` to the new version, for example
   `KURA_VERSION=1.0.1`, then `docker compose pull && docker compose up -d`.
   Without it, `compose.yaml` names the version it came with, so nothing changes
   until you do. Binary: stop, replace the file, start.

Database changes run at startup and only move forward. `kura migrate` applies
them without starting the server. Before changing an existing SQLite database,
Kura copies it to `kura.db.before-<change>` in the data folder; delete old copies
when you no longer need them. It does not do this for PostgreSQL.

Do not start an older version on an upgraded database. To go back, restore the
backup made before the update.

### Change-over without downtime (PostgreSQL)

Use the blue-green Compose setup when startup or a migration takes long enough
that restarting one container would pause or fail requests past the proxy wait
window. SQLite keeps the short single-container restart because only one server
can write to SQLite at a time. After a successful switch, `changeover.sh` writes
the new slot's version (`KURA_BLUE_VERSION` or `KURA_GREEN_VERSION`) into
`.env` so later `docker compose` commands keep that version.

> **From 2.4.0 to a later version only.** Version 2.3.0 does not hold the
> PostgreSQL lock for background work, so running 2.3.0 beside 2.4.0 would send
> reminders, emails and webhooks twice. Update from 2.3.0 to 2.4.0 with the
> normal stop-and-start update first.

What it needs:

- PostgreSQL with session-mode connections (not transaction pooling, because the
  background-job lock is a session advisory lock).
- A reverse proxy that switches backends without dropping traffic (the example
  uses Caddy).
- The same `KURA_SECRET_KEY` on both servers (or the same shared `data` volume
  holding `secret.key`). Keep `KURA_TRUST_PROXY=true`.

The root `compose.yaml` binds `127.0.0.1:8080:8080` on the host, so two Kura
containers cannot run side by side with it. The setup in `deploy/` removes the
fixed host port from `kura-blue` and `kura-green`; only Caddy (`proxy`)
publishes ports `80` and `443` and reaches both servers by service name
(`kura-blue:8080` and `kura-green:8080`) on a private Docker network. If you
run Caddy on the host instead of in Compose, publish distinct loopback ports
such as `127.0.0.1:8081:8080` and `127.0.0.1:8082:8080` and update the proxy
config accordingly.

**Files to copy into one directory on your server:**

- [deploy/compose.yaml](../deploy/compose.yaml)
- [deploy/changeover.sh](../deploy/changeover.sh) (make it executable with `chmod +x changeover.sh`)
- [deploy/caddy/Caddyfile](../deploy/caddy/Caddyfile)
- [deploy/caddy/upstream.caddy](../deploy/caddy/upstream.caddy)

Keep `caddy/` mounted as a directory (`/etc/caddy`), not as single files, so
atomic updates to `upstream.caddy` are visible to `caddy reload`.

**First start:**

Create `.env` next to `compose.yaml` (using your real domain for
`KURA_BASE_URL` and `KURA_SITE_ADDRESS` to get automatic HTTPS from Caddy):

```sh
cat > .env <<EOF
POSTGRES_PASSWORD=$(openssl rand -hex 24)
KURA_SECRET_KEY=$(openssl rand -hex 32)
KURA_BASE_URL=https://kura.example.com
KURA_SITE_ADDRESS=kura.example.com
KURA_BLUE_VERSION=2.4.0
EOF
docker compose --profile blue up -d
```

If you already run PostgreSQL with the root `compose.yaml` on version 2.4.0,
stop it and start `deploy/compose.yaml` in a folder with the same Compose
project name (`name: kura` keeps the existing `kura_data` and `kura_db`
volumes), setting `KURA_SECRET_KEY` to your existing key if you set one.

**Changing over to a new version:**

Back up first, then run `changeover.sh` with the target version:

```sh
./changeover.sh 2.7.1
```

The script works in this order:

1. Pulls the new image into the idle slot (`kura-green` when `kura-blue` is
   active, or the other way round).
2. Starts the new container beside the old one with `--no-deps --force-recreate`.
   Migrations run on startup while the old server keeps answering traffic.
3. Polls `http://kura-<new>:8080/api/v1/ready` from the `proxy` container up to
   `--timeout` seconds (default `120`). If it never answers `{"ready":true}`,
   the script prints the last 50 log lines, removes the failed container, and
   exits without touching Caddy or the old container.
4. Atomically rewrites `caddy/upstream.caddy` and runs
   `caddy reload --config /etc/caddy/Caddyfile`. If reloading fails, it
   restores the previous `upstream.caddy`, removes the new container, and leaves
   `.env` untouched.
5. Writes the new slot's version (`KURA_BLUE_VERSION` or `KURA_GREEN_VERSION`)
   into `.env` atomically (keeping all other lines, owner, and mode unchanged;
   if there is no `.env`, it prints which line to set), then stops the old
   container (unless `--keep-old` is passed).

Options: `--timeout SECONDS` (readiness limit), `--keep-old` (leave the old
container running for quick rollback), `--no-pull` (skip pulling when using a
locally built image), `--dir PATH` (if running the script from another folder),
`--digest sha256:HEX` (pin the image to a manifest digest), and for Caddy
running on the host instead of in a container: `--upstream-file PATH`,
`--caddy-reload CMD` (include `sudo` when needed), `--blue-upstream ADDR`, and
`--green-upstream ADDR`.

Your own settings stay. In the upstream file the script changes only the address
in the line `reverse_proxy ADDR` or `to ADDR`, so that file may also hold just
`to 127.0.0.1:8090` for an `import` inside your own `reverse_proxy` block. A
`compose.override.yaml` beside `compose.yaml` is used. A database that runs
elsewhere is fine: leave the service `db` out. When `.env` names the active place
in `COMPOSE_PROFILES`, the script keeps it up to date.

**What happens during the switch:**

- **Live connections (`/api/v1/live`):** Caddy closes WebSockets on reload
  (default `stream_close_delay` is `0`), and stopping the old container also
  sends `1001 Going Away`. Open browsers reconnect to the new server and refetch
  everything, so events written between the two are not lost.
- **Runner and wake polls (`/api/v1/runner/poll`, `/api/v1/wake/poll`):**
  stopping the old container ends waiting polls immediately with an empty `200`
  without taking new work, so they reopen on the new server right away. With
  `--keep-old`, open polls finish within their 25-second timeout and then move
  to the new server.
- **Idle connections:** Caddy closes connections that carry no request at that
  moment. Browsers and HTTP libraries open a new one; a client of your own must
  not send on a connection that the other side has closed.
- **In-flight writes:** Caddy lets active requests finish on the old container,
  and Kura waits up to 15 seconds (`stop_grace_period: 20s`) before exiting.
- **Background jobs:** only the server holding the PostgreSQL advisory lock
  runs reminders, emails, webhooks, and repository reads. Stopping the old
  container finishes running work and releases the lock so the new server takes
  over right away.
- **Upload and download links:** one-use links from `prepare_upload` and
  `get_file` are stored hashed in PostgreSQL, so links created before the
  switch keep working after it.
- **Backups during overlap:** `kura backup` and `kura backup --check` on
  PostgreSQL refuse databases whose latest migration version they do not know,
  so run them with the new version after switching.

**Going back (rollback):**

Pass `--keep-old` when you want the option to switch back immediately:

```sh
./changeover.sh --keep-old 2.7.1
# If something looks wrong while kura-blue is still running:
./changeover.sh --rollback
```

`--rollback` checks that the old container is still running and reports ready,
switches Caddy back to it, and stops the rejected container (unless
`--keep-old` is passed). Because each forward switch only updates the target
slot's version in `.env`, the previous slot keeps its version line there and
rollback leaves `.env` unchanged. Rollback only switches traffic back; it does
**not** undo database migrations (which remain compatible with the previous
release). If the old container has already stopped, start a version compatible
with the schema or restore the backup taken before the update.

### Updates by themselves

A server that runs Kura with Compose can install newer signed releases
automatically and roll back when the new version does not stay healthy. It is
**off by default**. GitHub only builds and signs releases; it never receives
access to your server, and Kura itself never receives access to Docker.

**What it needs:**

- Kura running with Docker Compose (`deploy/compose.yaml` for PostgreSQL
  blue-green, or `compose.yaml` for a single container).
- The release includes `images.json` (image digests for `kura`, `kura-runner`,
  and `kura-builder`, `needs_approval`, and `min_changeover_version`), covered
  by `SHA256SUMS` and `SHA256SUMS.sig`.
- The host files [deploy/autoupdate.sh](../deploy/autoupdate.sh) (make it
  executable with `chmod +x autoupdate.sh`),
  [deploy/kura-autoupdate.service](../deploy/kura-autoupdate.service), and
  [deploy/kura-autoupdate.timer](../deploy/kura-autoupdate.timer) (or a cron
  entry).

**How to switch it on:**

1. Copy `autoupdate.sh`, `changeover.sh` (for blue-green), `kura-autoupdate.service`,
   and `kura-autoupdate.timer` onto the host. The service runs as root unless you
   name a user who may use Docker and, with Caddy on the host, change its files. Adjust `WorkingDirectory` and `ExecStart` in the service unit
   for your Compose directory (pass `--runner-dir PATH` to update a paired
   runner on the same host, and `--upstream-file` / `--caddy-reload` /
   `--blue-upstream` / `--green-upstream` when Caddy runs on the host).
2. Enable the timer so it runs every 5 minutes (one instance at a time):

   ```sh
   sudo cp kura-autoupdate.service kura-autoupdate.timer /etc/systemd/system/
   sudo systemctl daemon-reload
   sudo systemctl enable --now kura-autoupdate.timer
   ```

   Without systemd, add a cron line (the script locks itself):

   ```cron
   */5 * * * * /srv/kura/autoupdate.sh --dir /srv/kura >>/var/log/kura-autoupdate.log 2>&1
   ```

3. Open Settings, Administration, System and choose **Allowed versions**:
   - **Off** (default).
   - **2.4.x only** (same second number; note that Kura also ships new features
     when raising the third number, and `needs_approval` in the release decides
     when an administrator must approve it).
   - **All of 2.x** (same first number).

   Keep **Wait before installing** at **24 hours** (recommended so faulty
   releases are withdrawn or noticed before your server installs them). You can
   also set an optional quiet window (hours of the day in a chosen time zone
   when updates wait).

**What happens on each run:**

1. The host script runs `kura autoupdate next --layout <layout>` inside the
   active container. It stops if updates are off, paused, awaiting approval,
   waiting for the delay or quiet window, outside the chosen range, previously
   rolled back (also tracked locally in `.autoupdate-rejected` beside `.env`
   until **Install now** lifts it), waiting after earlier failures (retried
   after 1, 6, and 24 hours, then only with **Install now**), incompatible with
   blue-green change-over, withdrawn, a draft, older than the running version,
   or unsigned/invalid. A bad signature is reported to administrators once
   (inbox and email) and never installed.
2. Before changing anything, it takes a backup with `kura backup` through the
   active container, reads it back with `kura backup --check`, verifies that it
   can be read on the host, and refuses to proceed if less than twice the backup
   size is free on disk. It keeps only the last 3 of its own backups
   (`kura-autoupdate-YYYYMMDD-HHMMSS.tar.gz`) and never deletes other files.
3. On blue-green PostgreSQL, it writes `.autoupdate-state` (`switching`) before
   calling `changeover.sh --keep-old` with the pinned digest, then watches for
   30 minutes. Three consecutive unready checks (a server that does not reach its
   database is unready), a container restart, or more than 2% server errors across
   at least 200 answers (or 20 errors when fewer). Server errors are answers of 500,
   not what GitHub, Jira, a sign-in provider or a mail server answered, nor a full
   disk for one upload. This triggers `changeover.sh --rollback`, writes the version to
   `.autoupdate-rejected`, and records `rolled-back` (retrying the report from
   `.autoupdate-pending-reports` on later runs if sending failed). If the host
   restarts in the middle, the next run resumes from `.autoupdate-state`
   (`switching`, `replacing`, `watching`, `rolling_back`, or `runner_update`).
4. On a single container (SQLite or single PostgreSQL), it pulls first, writes
   `.autoupdate-state` (`replacing`), stops, starts the new version, waits until
   ready, and watches for 5 minutes. It starts the old version again only when
   the release indicates its migrations leave the previous version working. **A
   rollback does not undo database migrations**, and for SQLite the
   pre-migration copy is **not** restored automatically because changes written
   since the update would be lost.
5. When `--runner-dir` is set, it updates each runner side by side (disabling
   restart on the old container so it finishes its jobs first; resuming cleanly
   if two runner containers remain after a host restart), then recreates its
   builder and proxy as described in [runner.md](runner.md#updating).

Before backing up, `autoupdate.sh` checks free space for Docker images (at
least `--min-free-gb`, default 3 GiB, on `/var/lib/containerd` and the Docker
root directory), and after a healthy update it removes unused older images of
the updated repositories while keeping the two newest versions and any image
used by a container (skipping a custom `KURA_BUILDER_IMAGE` repository and
warning without failing if a removal fails).

From 2.5.7 on, `autoupdate.sh` updates itself and `changeover.sh` (when used)
from each healthy signed release, verifying them with `kura autoupdate script`
and `SHA256SUMS.sig` before keeping `.old` copies and swapping both into place
with their permissions preserved. `compose.yaml` and `.env` are never touched.
If a file fails verification or was changed by hand, neither script is replaced
and the update still succeeds with a warning. After a "changed by hand"
warning, either keep your changes and update the scripts manually, or replace
both with the signed copies from the release; later updates then resume on
their own. Earlier releases without signed scripts log one line and continue.
A server running older scripts needs `autoupdate.sh` and, with blue-green (or
if present), `changeover.sh` put in place by hand once.

Administrators receive an inbox notice when an update finishes (no email on
success), inbox and email when a rollback, failure, or signature failure occurs,
and one notice if a fitting release is still not installed an hour after it
could have been because `next` has stopped calling in.

**How to stop it:**

Press **Pause** or set **Allowed versions** to **Off** under Settings,
Administration, System. To stop the host service completely, run
`sudo systemctl disable --now kura-autoupdate.timer` (or remove the cron line).

**What is not covered:**

Kubernetes, reverse proxies other than Caddy, and non-Compose `kura serve`
binary installations are not handled by `deploy/autoupdate.sh`.

### News of versions

Once a day Kura asks GitHub for the list of its releases and shows administrators under Settings, Administration,
System when there is a newer one. When a version repairs a security fault, they also get one
notice, in the inbox and by mail. Updating stays your step.

The question goes to `https://api.github.com/repos/emresimseeek/kura/releases` and says nothing about
your server: no version, no name, no number of users. As with every request, GitHub sees the address
it comes from. Turn it off with "Look for new versions once a day" under Settings, Administration,
Settings; the first look is an hour after the start, so there is time for that. A server
without internet works as before, and the page then says that there was no answer.

## Commands

Run these on the server with the same settings as Kura. With Compose, put
`docker compose exec kura /usr/local/bin/kura` in place of `./kura`. For
`restore` and `files copy`, use `docker compose run --rm kura` instead, as shown
in their sections.

| Command | What it does |
|---|---|
| `./kura serve` | Run the server (the default) |
| `./kura migrate` | Update the database and exit |
| `./kura user create [--admin] EMAIL NAME` | Add an account; asks for a password |
| `./kura user reset-password EMAIL` | Set a new password and end all sessions |
| `./kura user disable-2fa EMAIL` | Turn two-factor sign-in off |
| `./kura files copy --to s3` or `--to disk` | Copy all files between the data folder and the [bucket](#object-storage) |
| `./kura backup ARCHIVE` | Write the database and files into one archive |
| `./kura backup --to s3` | Send one archive to the [bucket for backups](#backups-in-a-bucket) |
| `./kura backup --list` | List the archives in that bucket |
| `./kura backup --check [--from s3] ARCHIVE` | Read an archive back and [tell whether it is good](#checks) |
| `./kura restore [--new-key] ARCHIVE` | Fill an empty installation from a backup |
| `./kura restore [--new-key] --from s3 NAME` | The same with an archive in the bucket |
| `./kura health` | Exit with an error if the server does not answer |
| `./kura runner` | Run paired agent jobs on this machine ([runner](runner.md)) |
| `./kura runner pair [--name N] URL CODE` | Pair this machine with a Kura server |
| `./kura runner install [--version V] [--dir DIR] PROGRAM` | Install or update one agent program |
| `./kura runner status` | Show pairing, disk use, sandbox status, and program sign-ins |
| `./kura build-worker` | Run the isolated build worker container |
| `./kura build-mcp` | Serve local build MCP tools over stdio (launched by the runner) |
| `./kura update [--check] [--version V]` | Update `kura` from a signed release (matches the configured server, or newest release when run manually without a server) |
| `./kura update --auto on\|off` | Turn automatic updates on or off (on by default) |
| `./kura update --undo` | Restore `kura.old` and skip that version until a newer release |
| `./kura version` | Print the version |

Client computers running `kura mcp` or `kura runner` check for a
matching signed release at most once every 24 hours in a detached background
process, keeping the version before as `kura.old` until the next update. Set
`KURA_AUTO_UPDATE=off` or run `kura update --auto off` to disable it.
Automatic updates never run for `kura serve`, development builds, containers,
unwritable binaries, or package-manager installs. A release is
installed only when its checksums carry a valid signature by the key in
`internal/update/keys.go`; pre-releases are not signed and never installed.

`kura mcp` runs on a client's computer and reads `KURA_URL` and `KURA_API_KEY` to
serve MCP over stdio, see [agents](agents.md#mcp).

## Accounts

### Invitations

Workspace owners and admins invite people under Settings, Workspace, Members,
with the role `admin`, `member` or `viewer`. A `member` or `viewer` can be limited
to chosen projects. Limited people see those projects and, of the workspace,
only its name, labels and the people in these projects: not the workspace wiki
or its templates.

An invitation link works once, for 14 days, and only for an account with the
invited address. It is mailed when email is set up; it is also shown once, so
you can hand it over yourself. A new link can be made, which ends the old one.
An invited person can register even while sign-up is closed.

### Email verification

An address is verified by opening a mailed verification or password reset link,
or by signing in through a provider with the same verified address. An
invitation link does not verify it, because the inviter sees that link too.

Unverified addresses get no notifications by mail and see no list of
invitations. With email set up, a new account is mailed a link (valid for 24
hours) and a changed address takes effect once its link is opened.

An administrator can require verification before sign-in, under Settings,
Administration, Settings. Administrators are exempt.

### Lost access

- **Password:** "Forgot password" on the sign-in page mails a link valid for one
  hour. Without email, an administrator creates a link valid for 24 hours, or you
  run `./kura user reset-password`.
- **Two-factor:** use a recovery code. If those are lost too, the operator runs
  `./kura user disable-2fa`. Password links do not turn two-factor sign-in off.

## Google and GitHub sign-in

Both are optional. A provider account can sign in only if it is already linked
to a Kura account (under Settings, Account, Security), if the sign-in starts
from an invitation link and its verified email is the invited one, or — for
Google only — if an administrator has added its verified Workspace hosted domain
(`hd`) under **Allowed domains for new accounts** (see step 5 below). Otherwise
it never opens sign-up. A provider sign-in does not ask for Kura's two-factor
code.

Set `KURA_BASE_URL` first, because the callback address is built from it.
An administrator can set up Google, GitHub and OpenID Connect directly under
Settings, Administration, Settings without restarting Kura (the page shows the
redirect address to copy and encrypts the client secret in the database).
Environment variables take precedence for a provider as a whole and make it
read-only on the screen, so existing installations do not change. An
administrator can still switch each provider on or off there.

### Google sign-in

1. In the Google Cloud console, open Google Auth Platform and configure the
   consent screen.
2. Under Clients, create an OAuth client of type "Web application".
3. Add the authorized redirect URI
   `https://kura.example.com/api/v1/auth/oauth/google/callback`.
4. Enter the client ID and client secret under Settings, Administration,
   Settings (or set `KURA_GOOGLE_CLIENT_ID` and `KURA_GOOGLE_CLIENT_SECRET` and
   restart).
5. Optionally list Google Workspace domains under **Allowed domains for new
   accounts** (empty by default; also editable when Google is configured by
   environment variables). Anyone signing in with a verified Google Workspace
   account whose verified ID token carries a matching `hd` claim gets an account
   without an invitation and without a workspace. Kura verifies the ID token's
   signature, issuer, audience (against the active client ID), expiry and nonce,
   and checks `hd` and `email_verified` — never the end of the email address
   and never a request parameter. Personal accounts without `hd` and existing
   accounts with the same email address are not let in or linked by it.

### GitHub sign-in

1. On GitHub, open Settings, Developer settings, OAuth Apps, New OAuth App.
2. Set the authorization callback URL to
   `https://kura.example.com/api/v1/auth/oauth/github/callback`.
3. Create a client secret.
4. Enter the client ID and client secret under Settings, Administration,
   Settings (or set `KURA_GITHUB_CLIENT_ID` and `KURA_GITHUB_CLIENT_SECRET` and
   restart).

## Single sign-on with OpenID Connect

People can use the sign-in that your team already has, when its server speaks OpenID Connect. There can be
one, beside Google and GitHub.

1. On that server, create a client (some call it an application) of the kind **confidential**, or "web", with a client
   secret and the **authorization code** flow. It has to sign its ID tokens with RS256 or another
   asymmetric method, which is the rule.
2. Enter this redirect address, with your `KURA_BASE_URL` in front:
   `https://kura.example.com/api/v1/auth/oauth/oidc/callback`.
3. Enter the issuer, client ID, client secret and optional button name under
   Settings, Administration, Settings (no restart needed). Kura reads the
   server's discovery document before saving and refuses if it cannot be reached
   or does not match.

   To configure it through environment variables instead (for example for a
   private server or local testing with `http://localhost`), set these and
   restart Kura:

   ```sh
   KURA_OIDC_ISSUER=https://id.example.com/realms/team
   KURA_OIDC_CLIENT_ID=kura
   KURA_OIDC_CLIENT_SECRET=...
   KURA_OIDC_NAME=Example ID
   ```

   The issuer is the address exactly as the server calls itself: open it with
   `/.well-known/openid-configuration` behind it and copy the value of `issuer`, with or without a slash at the
   end. When the two differ, the log of Kura (or the error when saving on the screen) shows both.
4. The sign-in page now has the button "Continue with Example ID".

Kura must reach the server, and the browsers of your people too. When entered on the screen, all of its
addresses must be public `https://` addresses (local and private network addresses are refused). With
`KURA_OIDC_ISSUER`, plain `http` works for `localhost` and private `https://` addresses are allowed too. When its certificate comes from
an authority of your own, point `SSL_CERT_FILE` at a file with the certificate of that authority (on Linux). With
Compose, mount that file into the container and add the variable under `environment` in `compose.yaml`, because it is not
listed there.

**Who gets in**

- Who has an account already signs in once with the password and links the server under Settings, Account,
  Security. Kura never links an account because the email address is the same, since whoever runs the
  sign-in server could then take it over.
- Who is new needs an [invitation](#invitations) to the same address. To let everybody join whom
  the server lets in, turn on "New people may join through Example ID" under Settings, Administration, Settings.
  They get an account without a workspace, and are then invited or added to one.
- Both need an address that the server calls verified. Many servers never do, and then nobody new gets in, which the log of
  Kura says once. `KURA_OIDC_TRUST_EMAIL=true` counts every address from there as verified. It is safe
  only where people cannot enter an address of somebody else themselves.

Who may do what is decided in Kura; groups and roles from the server are not read. A later change of a name or
an address there changes nothing here.

**Good to know**

- The password stays a way in, so a sign-in server that is down keeps nobody out who has one. Give at
  least one administrator a password.
- Signing out of Kura does not sign out there. **Blocking somebody there does not end their session
  here**, which goes on while it is used and ends after 30 days without use: "End all sessions" and "Disable" under
  Settings, Administration, Users end it at once. Without "Disable", somebody who has a password here can still sign in with it. API keys end only with "Disable" or when they are revoked.
- Kura's two-factor code is not asked for, because the server decides how safe its sign-in is.
- Before you switch it off or remove the settings, tell people without a password to set one. Later they need
  "Forgot your password?" or a link from an administrator. The links stay, and count again when the same
  server is back.
- With another issuer nobody is linked any more. Existing links stay only until a person links to the new server; after that they must link once more if you switch back. People sign in with their password and link again.

### SAML and LDAP

Kura does not implement SAML, LDAP, or SCIM directly. Teams that authenticate
with SAML or LDAP can place [Keycloak](https://www.keycloak.org/) or
[Authentik](https://goauthentik.io/) in front of Kura as an identity broker that
speaks OpenID Connect to Kura:

1. Connect your SAML identity provider or LDAP directory inside Keycloak (as an
   Identity Provider or User Federation) or Authentik (as a SAML/LDAP source).
2. Create a confidential OpenID Connect client in Keycloak or Authentik with
   the authorization code flow, asymmetric signing (for example RS256), and the
   redirect URI `https://kura.example.com/api/v1/auth/oauth/oidc/callback`.
3. Configure that issuer, client ID and client secret in Kura under Settings,
   Administration, Settings (or with the `KURA_OIDC_*` environment variables).

Roles, groups and deactivation still follow the rules above: Kura reads only
the user's identity and does not sync directory memberships or disable accounts
automatically.

## Following GitHub repositories

A workspace can connect GitHub, so that its projects show the releases, pull requests, commits and build results
of their repositories, and so that [runners](runner.md) can push job branches and open or merge pull requests. This has
nothing to do with signing in through GitHub, and there is nothing to configure on the server.

1. Whoever manages the workspace opens Settings, GitHub and connects an account. GitHub creates an app that belongs
   to this account. New apps ask for `metadata`, `checks`, `statuses`, `issues`, and `actions` read plus `contents`
   and `pull_requests` write, and subscribe to `release`, `create`, `push`, `pull_request`, `pull_request_review`,
   `pull_request_review_comment`, `check_suite`, `issues`, and `issue_comment`. For an organization, one of its owners has to do it.
2. Install the app at GitHub and choose the repositories that Kura may access.
3. In the settings of a project, under Code, choose its repository. Kura shows first what it will take over.

Where an organization allows no apps, connect a fine-grained token instead. It gives no build results and stays read-only.

**App logo**

GitHub does not let an app manifest or the REST API set an app's logo, so new apps start with a default identicon
and existing apps keep whatever picture they have. To show the Kura logo next to the app and its pull requests,
open Settings, GitHub, open the menu (`…`) of the app, and choose **Add the Kura logo**. In the dialog, download
the logo file (`kura-logo.png`, 512×512 PNG, under 1 MB; GitHub recommends at least 200×200 px) and open the
app's settings page on GitHub:

- Personal account: `https://github.com/settings/apps/<app-slug>` (or Settings, Developer settings, GitHub Apps, Edit)
- Organization: `https://github.com/organizations/<org>/settings/apps/<app-slug>` (or organization Settings, Developer settings, GitHub Apps, Edit)

Under **Display information**, choose **Upload a logo**, select the downloaded PNG, and click **Set new avatar**.
The **Badge background color** field appears after uploading if you want to set one (for example `#000000`).

**What the server needs**

- Kura has to reach `https://api.github.com`. It calls no other address for this.
- With a `KURA_BASE_URL` that starts with `https://`, GitHub sends a message when something happens, and Kura looks at
  once. The app gets this address when it is created. When you change `KURA_BASE_URL` later, change the
  addresses in the settings of the app at GitHub too.
- If a firewall, a proxy with a sign-in or a list of allowed addresses stands in front of Kura, let `POST` requests to
  paths that start with `/api/v1/git/github/` through. GitHub lists the addresses it sends from as
  `hooks` in <https://api.github.com/meta>; they can change. Kura checks the signature of every message before it
  reads it.
- **GitHub cannot reach the server**, because it runs at home or in a private network, or because the messages are
  held back: everything works all the same. Kura looks every 5 minutes, with and without messages. The one thing that
  only comes by message is a draft of a release, which otherwise appears once it is published.
- A server that was off for a while finds everything at its next look.
- An app that was created before 2.1 keeps following repositories without changes. To receive issue or pull request review events, enable `Issues`, `Issue comment`, `Pull request review`, and `Pull request review comment` under Permissions & events at GitHub. To let runners push, open or merge pull requests, and read failed CI logs, also approve `Contents: write`, `Pull requests: write`, and `Actions: read` there. Reader tokens remain read-only.
- Kura does not ask for GitHub's `Workflows` permission. Pushing commits that add, change, or delete files under `.github/workflows` is rejected by GitHub; a person decides about those changes and the commit stays on the runner.

Under Settings, GitHub, stands when the last message came. The access is stored encrypted with
`KURA_SECRET_KEY`. Disconnecting deletes it here; the app or token itself you delete at GitHub.

## Public projects

A project's visibility can be set to public under its access settings. Anyone
with the link (`/public/PROJECT_ID`) can then read it without signing in. Nobody
can change anything that way.

| Visible | Not visible |
|---|---|
| Project key, name, description and icon | People |
| Statuses, issue types, and the labels used in the project | Comments and history |
| Issue keys, titles and descriptions | Time entries and custom fields |
| Type, status, priority, labels, parent and subtask counts | Issue links, web links and attached files |
| Start, due, created, updated and resolved dates | Wiki pages and agents |
| | Archived and trashed issues |

Mentions of people and pages, images and links that point into your Kura server
are removed from descriptions. Ordinary text is not filtered, so check titles
and descriptions for names and secrets before publishing. Whatever someone or an
agent writes there later is public at once, so give agents write access to such a
project only if you want that. An archived project is
no longer public.

## Import and export

Export needs read access to the project.

| Format | Contents |
|---|---|
| CSV | The issues of a project |
| JSON | A project: workflow, fields, labels, its own [standards](standards.md), sprints, releases, people, issues, links, comments, time entries, pages with revisions, and templates for issues and pages |
| Markdown (ZIP) | The pages of a wiki as folders of `.md` files, with their attached files |

JSON leaves out attached files, issue history, archived members, trashed
items, and GitHub accounts with their connected repositories, so it is not a backup. Releases say
under which tag and address they are public, and issues keep the addresses of their pull requests. An import connects
nothing. Email addresses are left out for viewers and
limited members. Drafts are exported only for people who can write.

Import under Settings, Workspace, Import and export:

- **Kura JSON** always makes a new project. Issue numbers, dates and visibility
  are kept, so a public project stays public. If the key is taken, choose another.
- **Markdown** adds pages to a wiki, see below.
- **CSV** adds issues to an existing project. The columns are
  `key,title,description,type,status,priority,assignee_email,parent_key,sprint,estimate,start_date,due_date,labels`,
  with labels separated by commas. Only `title` is required; `key` serves to
  match `parent_key`; unknown names fall back to the default. At most 5,000 rows.

People are matched by email among those with access; others are left empty and
listed. To keep comments, time and page versions in the name of those who made
them, import as an owner or administrator of the workspace: anybody can write
such a file, so for everyone else the names stay as text, marked as imported.
Add the people to the workspace first. An import notifies nobody and starts no
agent. The file may have up to 64 MB, whatever the upload limit is. Where [standards](standards.md) are on, incomplete
issues and pages keep their status and are marked and counted. Cells that a spreadsheet
would run as a formula get a leading apostrophe, which importing removes.

### Markdown

A ZIP of Markdown files becomes pages of a wiki, under the same settings or with the button of an empty wiki. Before
anything is made, Kura shows the tree of pages, the links that lead nowhere and the files that are left out.

- Folders become pages with the pages in them below. The text of a folder is that of `Guides.md` beside `Guides/`, or of the
  `README.md` or `index.md` in it.
- The title is `title` in the block of settings on top (front matter), the first heading of level 1, or the name of the file.
- Links between the files and pictures work afterwards. SVG pictures are attached, but not shown.
- The Markdown export of a wiki comes back with its tree, order, icons, drafts, archived pages, attached files and "Replaced by". Upload the ZIP
  as it is: packed again it is a ZIP like any other. Labels, comments, versions and confirmations are not in it or do not count here; the JSON
  export of a project keeps the first three.
- All pages belong to whoever imports. Nobody is notified, and no agent or webhook starts.

The ZIP may have up to 256 MB with 10,000 files, 5,000 pages and 16 MB of text, and 1 GB unpacked. A single file may be as large as an upload.
The pages may mention 20,000 different issues and other pages of Kura. Folders may be 20 deep; a Markdown export comes back with as many levels as the wiki
has, except pages whose path in the ZIP is longer than 2,500 bytes.
While it is read it lies in the data folder, which needs that much room for it, and a proxy in front of Kura has to let a request of that size through.
An import with 16 MB of text can take up to a minute, above all with PostgreSQL. With SQLite nobody else can save while the pages are written, which
is the smaller part of that time: saving waits, and fails when it has waited for 10 seconds, as it can on a slow or busy machine. Reading goes on. So
import a large wiki in parts, or when nobody works. With PostgreSQL only changes to the same wiki wait.

## Calendar feed

Under Settings, Account, Calendar feed, create a feed (ICS) to subscribe to in a
calendar application. It lists the due dates of issues assigned to you, or of
all issues of one project. Each entry has the key, title and link, not the
description.

The address contains a secret token and needs no sign-in. It is shown once, and
you have one feed at a time: creating a new one or removing it ends the old
address. It is built from `KURA_BASE_URL`.

## Limits

- One server per database, so no high availability.
- Sign-in with a password, Google, GitHub or one OpenID Connect server; no built-in SAML, LDAP or SCIM (connect SAML or LDAP via Keycloak or Authentik, see [SAML and LDAP](#saml-and-ldap)).
- No plugins, and GitHub is the only ready-made integration; there are webhooks and an API.
- No mobile app, and no editing of one page by several people at the same time.
