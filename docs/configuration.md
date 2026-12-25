# Configuration

The server is set up with environment variables, and all have defaults. With
Compose, put them in a file named `.env` next to `compose.yaml`; only the ones
listed under `environment` there reach the container. Sign-up, sign-in methods
and similar choices, such as the daily look for a
[new version](install.md#news-of-versions), are under Settings, Administration.

| Setting | Default | Meaning |
|---|---|---|
| `KURA_ADDR` | `127.0.0.1:8080` (image: `0.0.0.0:8080`) | Listen address |
| `KURA_DATA_DIR` | `./data` (image: `/data`) | Database, files and secret key. With local file storage, new uploads are refused with 507 `no_space` if free space would fall below the smaller of 1 GiB and 5% of the volume |
| `KURA_DATABASE_URL` | empty, meaning SQLite in the data folder | `postgres://...` to use [PostgreSQL](install.md#postgresql) |
| `KURA_BASE_URL` | derived from the address (Compose: `http://localhost:8080`) | The address people type into the browser, without a path |
| `KURA_SMTP_URL` | empty, meaning no email | `smtp://user:password@host:587` (STARTTLS) or `smtps://user:password@host:465`, see [email](install.md#email) |
| `KURA_SMTP_FROM` | the SMTP user if it is an address, else `kura@` and the host of `KURA_BASE_URL` | Sender address |
| `KURA_GOOGLE_CLIENT_ID`, `KURA_GOOGLE_CLIENT_SECRET` | empty, meaning no Google sign-in | [Setup](install.md#google-sign-in) |
| `KURA_GITHUB_CLIENT_ID`, `KURA_GITHUB_CLIENT_SECRET` | empty, meaning no GitHub sign-in | [Setup](install.md#github-sign-in) |
| `KURA_OIDC_ISSUER` | empty, meaning no such sign-in | Address of an OpenID Connect server exactly as it calls itself, such as `https://id.example.com/realms/team`. [Setup](install.md#single-sign-on-with-openid-connect) |
| `KURA_OIDC_CLIENT_ID`, `KURA_OIDC_CLIENT_SECRET` | empty | The client that was created there, needed with the address |
| `KURA_OIDC_NAME` | none | What the button on the sign-in page calls it, at most 40 characters. Without one it is "single sign-on" there, and `Single sign-on` in the log |
| `KURA_OIDC_TRUST_EMAIL` | `false` | `true` counts every email address from there as verified. Only where people cannot enter an address of somebody else |
| `KURA_SECRET_KEY` | generated in the data folder | 64 hexadecimal characters; encrypts stored secrets |
| `KURA_MAX_UPLOAD_MB` | `25` | Largest file upload, 1 to 2048 |
| `KURA_S3_ENDPOINT`, `KURA_S3_BUCKET` | empty, meaning files are kept in the data folder | URL and bucket of an S3-compatible [object storage](install.md#object-storage) |
| `KURA_S3_ACCESS_KEY_ID`, `KURA_S3_SECRET_ACCESS_KEY` | empty | Access to the bucket, needed with it |
| `KURA_S3_REGION` | empty, meaning the storage is asked | Region of the bucket |
| `KURA_S3_PREFIX` | empty | Path inside the bucket, such as `kura` |
| `KURA_S3_PATH_STYLE` | empty, meaning by the endpoint | `true` for `https://host/bucket`, `false` for `https://bucket.host` |
| `KURA_TRUST_PROXY` | `false` | `true` behind a [reverse proxy](install.md#reverse-proxy) that sets `X-Forwarded-For` |
| `KURA_ALLOW_PRIVATE_WEBHOOKS` | `false` | `true` to allow webhooks to local addresses and plain HTTP |
| `KURA_BACKUP_DIR` | empty, meaning none | Folder for a [nightly backup](install.md#nightly-backups) |
| `KURA_BACKUP_KEEP` | `7` | How many nightly backups to keep in each place. The newest one that was read back without a fault always stays |
| `KURA_BACKUP_S3_ENDPOINT`, `KURA_BACKUP_S3_BUCKET` | empty, meaning none | URL and private bucket of an S3-compatible storage for [nightly backups](install.md#backups-in-a-bucket), besides or instead of the folder |
| `KURA_BACKUP_S3_ACCESS_KEY_ID`, `KURA_BACKUP_S3_SECRET_ACCESS_KEY` | empty | Access to that bucket, needed with it |
| `KURA_BACKUP_S3_REGION`, `KURA_BACKUP_S3_PREFIX`, `KURA_BACKUP_S3_PATH_STYLE` | empty | Same meaning as the `KURA_S3_` settings |
| `KURA_VERSION` | `1.9.1` | Compose only: the version to run |

When neither `GOMEMLIMIT` nor `GOGC` is set, `kura serve` adjusts Go's soft memory limit after each garbage collection to `max(30 MiB, non-heap runtime memory + 1.6 * live heap)`; setting either variable leaves Go's runtime tuning unchanged.
