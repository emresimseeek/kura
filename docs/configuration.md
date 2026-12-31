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
| `KURA_IMPORT_PRIVATE_HOSTS` | empty, meaning HTTPS and public addresses only | Comma-separated exact `host:port` entries allowed for imports on private networks and plain HTTP (no wildcards or networks). Cloud metadata addresses stay refused |
| `KURA_BACKUP_DIR` | empty, meaning none | Folder for a [nightly backup](install.md#nightly-backups) |
| `KURA_BACKUP_KEEP` | `7` | How many nightly backups to keep in each place. The newest one that was read back without a fault always stays |
| `KURA_BACKUP_S3_ENDPOINT`, `KURA_BACKUP_S3_BUCKET` | empty, meaning none | URL and private bucket of an S3-compatible storage for [nightly backups](install.md#backups-in-a-bucket), besides or instead of the folder |
| `KURA_BACKUP_S3_ACCESS_KEY_ID`, `KURA_BACKUP_S3_SECRET_ACCESS_KEY` | empty | Access to that bucket, needed with it |
| `KURA_BACKUP_S3_REGION`, `KURA_BACKUP_S3_PREFIX`, `KURA_BACKUP_S3_PATH_STYLE` | empty | Same meaning as the `KURA_S3_` settings |
| `KURA_VERSION` | `2.7.1` | Compose only: the version to run |

When neither `GOMEMLIMIT` nor `GOGC` is set, `kura serve` adjusts Go's soft memory limit after each garbage collection to `max(30 MiB, non-heap runtime memory + 1.6 * live heap)`; setting either variable leaves Go's runtime tuning unchanged.

## Runner, build worker, and client settings

These variables apply to `kura runner`, `kura build-worker`, `kura build-mcp`, `kura mcp`, `kura update`, and `runner/compose.yaml`.

| Setting | Default | Meaning |
|---|---|---|
| `KURA_URL` | empty | Server address for `kura mcp` and `kura update` (falls back to the paired runner's address for `kura update`) |
| `KURA_API_KEY` | empty | API key for `kura mcp` |
| `KURA_MCP_URL` | empty | Exact MCP endpoint URL when `kura mcp` proxies a specific server |
| `KURA_RUNNER_DIR` | `<user config dir>/kura/runner` (image: `/data/runner`) | Folder holding `runner.json`, clones, worktrees, jobs, and state |
| `KURA_RUNNER_RESTART` | `false` | `1`, `on`, `true`, or `yes`: exit cleanly when idle after an update so systemd or launchd restarts `kura runner` |
| `KURA_RUNNER_FINISH_MINUTES` | `120` | Minutes a replaced `kura runner` keeps running its active jobs before stopping them, committing local work, and returning them to the queue (`0..1440`; `0` stops immediately on replacement; overrides `finish_minutes` in `runner.json`). Matches the default per-job time limit (`120` min) so a running job and its test round can finish in the same session without keeping an old process alive indefinitely |
| `KURA_BUILD_DIR` | `/work` | Root volume for `kura build-worker` |
| `KURA_BUILD_SOCKET` | `/run/kura-build/build.sock` | Unix socket between `kura runner` and `kura build-worker` (overridden by `build_socket` in `runner.json`) |
| `KURA_BUILD_WAIT_SEC` | `1200` | Wait window in seconds for `kura build-mcp` (max `7200`; OpenCode sets `20`, Antigravity sets `120`) |
| `KURA_AUTO_UPDATE` | empty (on) | `off`, `false`, `0`, or `no` disables automatic 24-hour update checks for `kura mcp` and `kura runner` |
| `KURA_UPDATE_STATE_DIR` | `<user config dir>/kura` | Folder holding `update.json` and `update.lock` |
| `KURA_BUILDER_IMAGE` | `ghcr.io/emresimseeek/kura-builder:${KURA_VERSION}` | `runner/compose.yaml` only: custom builder image providing `/usr/local/bin/kura` |
| `KURA_APPARMOR` | `docker-default` | `runner/compose.yaml` only: set to `kura-runner` on Ubuntu 24.04+ after loading `runner/apparmor-kura-runner` |
| `CLAUDE_CODE_OAUTH_TOKEN` | empty | Optional headless token forwarded by `kura runner` only to `claude`, scrubbed from logs and never stored |
| `KURA_BUILD_PROXY_LISTEN` | `:3128` | `kura build-proxy` listen address inside the internal build network |
| `KURA_BUILD_PROXY_CONTROL` | `/run/kura-proxy/proxy.sock` | `kura build-proxy` unix control socket path (mode `0600`) |
| `KURA_BROWSERS` | `2` | `kura runner`: how many jobs may use the headless browser of the builder at once (`0` is off, at most `8`; overrides `browsers` in `runner.json`) |
| `KURA_BUILD_PROXY_SOCKET` | empty | `kura runner` path to the `build-proxy` control socket (overridden by `build_proxy_socket` in `runner.json`) |
| `KURA_BUILD_PROXY_ADDR` | empty | `kura runner` address of `build-proxy` as reached by the build container (e.g. `proxy-alice:3128`; overridden by `build_proxy_addr`) |

Runner job step and finished build retention (`job_steps_days`, default `30`, range `1..3650`) is configured under Settings, Administration, Settings. Project runner policies (`agents_run`, `agents_rights`, `agents_build`, `agents_coauthor`, `build_minutes`, `build_setup`, `build_net_list`, `build_net_hosts`, `agents_internet`, `agents_found`, `agents_new_issues`, `agents_merge`, `agents_ci_attempts`, `agents_month_tokens`, `agents_reviewer_id`, `agents_review_rounds`) and per-agent limits (`max_job_tokens`, `max_day_tokens`, `brain_after_web`, `at_once`, `max_minutes`) are configured in the web app or [API](api.md). On new projects, adding the first agent below the lead with a valid reviewer enables `agents_merge = auto`, `agents_rights = full`, and default `merged_status_id` on enabled repositories without one; existing projects keep their stored settings and merge rules.
