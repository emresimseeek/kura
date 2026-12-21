# Installation

Start with the quick start in the [README](../README.md). This page covers what
comes after. Run one Kura instance per database.

## Reverse proxy

Run a proxy on the same machine to add HTTPS. Then tell Kura its public address
and that the proxy can be trusted for client addresses:

```sh
KURA_BASE_URL=https://kura.example.com
KURA_TRUST_PROXY=true
```

With Compose, put these lines in `.env` and run `docker compose up -d`.

Set `KURA_TRUST_PROXY=true` only if every request comes through the proxy and
the proxy overwrites `X-Forwarded-For`. Otherwise a client can fake its address
and get around sign-in rate limits.

### Caddy

Caddy gets a certificate, passes WebSocket connections and replaces
`X-Forwarded-For` from untrusted clients by default.

```caddy
kura.example.com {
    reverse_proxy 127.0.0.1:8080
}
```

### nginx

Live updates use a WebSocket at `/api/v1/live`, which needs the `Upgrade`
headers.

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

    client_max_body_size 30m;   # a little above KURA_MAX_UPLOAD_MB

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

## PostgreSQL

SQLite needs no setup and suits most teams. To use PostgreSQL instead, choose it
before adding data: changing `KURA_DATABASE_URL` later does not move anything.
Kura is tested with PostgreSQL 18.

With Compose, uncomment the blocks marked "PostgreSQL" in `compose.yaml`
(replacing the first `KURA_DATABASE_URL` line), then:

```sh
echo "POSTGRES_PASSWORD=$(openssl rand -hex 24)" >> .env
docker compose up -d
```

With your own server, create a database and a user that owns it:

```sh
KURA_DATABASE_URL='postgres://kura:PASSWORD@db.example.com:5432/kura?sslmode=verify-full' ./kura serve
```

Uploaded files stay in the data folder even with PostgreSQL.

## Backups

`kura backup` writes the database and files into one archive, on both databases:

```sh
# binary, run with the same KURA_* settings as the server
./kura backup /srv/backups/kura-$(date +%F).tar.gz

# Compose
docker compose exec kura /usr/local/bin/kura backup /data/kura-backup.tar.gz
docker compose cp kura:/data/kura-backup.tar.gz ./kura-$(date +%F).tar.gz
```

Keep copies on another machine, and test a restore now and then. Keep
`secret.key` from the data folder (or your `KURA_SECRET_KEY`) with them; without
it, two-factor secrets and webhook secrets cannot be decrypted.

### Full copy and restore

A copy of the stopped data folder is a complete SQLite backup. With a binary,
stop the server and copy the folder; to restore, put it back. With Compose:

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

With PostgreSQL, the copy above holds only files and the secret key. Dump the
database at the same time, with Kura stopped:

```sh
docker compose exec db pg_dump -U kura -Fc kura > kura-db.dump

# restore
docker compose exec -T db pg_restore -U kura -d kura --clean --if-exists < kura-db.dump
```

## Updating

1. Read the [changelog](../CHANGELOG.md).
2. Back up.
3. Compose: `docker compose pull && docker compose up -d`. To stay on one
   version, set `KURA_VERSION=0.1.0` in `.env` and raise it when you update.
   Binary: stop, replace the file, start.

Database changes run at startup and only move forward. Before changing an
existing SQLite database, Kura copies it to `kura.db.before-<change>` in the data
folder. It does not do this for PostgreSQL. To go back to an older version,
restore the backup made before the update.

## Lost access

Run these on the server, with the same settings as Kura. With Compose, put
`docker compose exec kura /usr/local/bin/kura` in place of `./kura`.

```sh
./kura user reset-password person@example.com
./kura user disable-2fa person@example.com
```

## Google and GitHub sign-in

Both are optional. A provider account can sign in only if it is already linked
to a Kura account, or if its verified email matches an invitation. It never
opens sign-up. Set `KURA_BASE_URL` first, because the callback address is built
from it. Restart Kura after adding the values.

### Google sign-in

1. In the Google Cloud console, open Google Auth Platform and configure the
   consent screen.
2. Under Clients, create an OAuth client of type "Web application".
3. Add the authorized redirect URI
   `https://kura.example.com/api/v1/auth/oauth/google/callback`.
4. Set `KURA_GOOGLE_CLIENT_ID` and `KURA_GOOGLE_CLIENT_SECRET`.

### GitHub sign-in

1. On GitHub, open Settings, Developer settings, OAuth Apps, New OAuth App.
2. Set the authorization callback URL to
   `https://kura.example.com/api/v1/auth/oauth/github/callback`.
3. Create a client secret.
4. Set `KURA_GITHUB_CLIENT_ID` and `KURA_GITHUB_CLIENT_SECRET`.

## Import from source

The import reads a source installation and writes into an empty Kura database. It
never changes source, and it can be repeated after emptying Kura.

It copies users, workspaces, members, projects, columns, tasks with their
numbers, relations, labels, comments, activity, custom fields, time entries and
files. Passwords are not copied, so each person sets a new one (password reset
by email, or `kura user reset-password`). Integrations, plugins, billing and
calendar feeds are not carried over.

Secrets are read from environment variables, so they do not end up in shell
history. Type them with `read -rs`:

```sh
read -rs source_DATABASE_URL    # postgres://user:password@host:5432/source
read -rs AWS_ACCESS_KEY_ID     # object storage that holds source's files
read -rs AWS_SECRET_ACCESS_KEY
export source_DATABASE_URL AWS_ACCESS_KEY_ID AWS_SECRET_ACCESS_KEY

./kura import source \
  --database-url "$source_DATABASE_URL" \
  --s3-endpoint https://s3.example.com \
  --s3-bucket source \
  --s3-region us-east-1
```

With Compose, pass the variables through to a one-off container. The source
database and storage must be reachable from that container:

```sh
docker compose stop kura
docker compose run --rm -e AWS_ACCESS_KEY_ID -e AWS_SECRET_ACCESS_KEY kura \
  import source --database-url "$source_DATABASE_URL" \
  --s3-endpoint https://s3.example.com --s3-bucket source --s3-region us-east-1
docker compose start kura
```

Compare the counts per project in the import report with source before you stop
using it.
