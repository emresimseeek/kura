# Runner

`kura runner` runs your Kura agents on a machine or container you control.
It connects outward to your Kura server over HTTPS long polling.
It runs only agents owned by the person who paired it.

Supported program adapters: `claude code`, `codex`, `antigravity`, and `opencode`.

## Requirements and platforms

- Linux, macOS, and Windows are supported. For personal computers, see [runner-home.md](runner-home.md).
- On Windows, every agent program runs inside a kill-on-close Job Object assigned before the process resumes, and `kura runner autostart on|off|status` registers a user Task Scheduler logon task (no administrator rights, no service).
- The outer `bubblewrap` wall exists only on Linux. On macOS and Windows, only each program's own sandbox applies (shown once when pairing, in `kura runner status`, and on the runner in the web app).
- `git` 2.38 or newer is required for `git merge-tree --write-tree`.
- The `kura-runner` container image uses Debian 13.7 (glibc) because Antigravity CLI rejects musl libc (Alpine).
- None of the four agent programs require Node.js; all four ship native Linux binaries.
- The `kura-runner` image contains `kura`, `git`, `ca-certificates`, `/bin/sh`, `bubblewrap`, and `socat`.
- The companion `kura-builder` image uses Debian 13.7-slim and contains `kura`, `build-essential`, `pkg-config`, `git`, `python3`, `curl`, `file`, `ripgrep`, `xz-utils`, `ca-certificates`, and pinned `mise` (`v2026.12.6`).
- Neither image contains the four agent programs. Their licences do not allow redistributing them.

## Installing the agent programs

Install each program you use into your user home directory (or the container volume `/data`):
On a bare Linux machine, programs must be installed with `kura runner install` or system-wide; an install by a Node version manager in the home directory is not visible inside the wall.

```sh
kura runner install claude
kura runner install codex
kura runner install antigravity
kura runner install opencode
```

Pass `--version VERSION` to pin an exact release (for Claude Code, `stable` is also accepted).
Pass `--dir DIR` to change the target binary directory (default: `$HOME/.local/bin`).

What each install downloads and verifies (HTTPS only, host-allowlisted, never during a job):

- **Claude Code (`claude`)**: downloads from `downloads.claude.ai` and verifies SHA-256 and exact byte size from `manifest.json`. Anthropic also publishes `manifest.json.sig` (PGP fingerprint `31DD DE24 DDFA B679 F42D 7BD2 BAA9 29FF 1A7E CACE`); verify it externally with `gpg` if required.
- **Codex (`codex`)**: downloads from `releases.openai.com` (fallback: GitHub Releases `openai/codex`) and cross-checks SHA-256 against both release metadata and `codex-package_SHA256SUMS`. Extracts into `$XDG_DATA_HOME/kura-runner/codex/<version>/` and symlinks `codex` (and companion binaries) into `$HOME/.local/bin`. Releases also include `.sigstore` bundles for optional `cosign` verification.
- **Antigravity (`agy`)**: downloads from the official Antigravity manifest host and `storage.googleapis.com`, verifies SHA-512, and rejects musl Linux. Its manifest serves only the current version, so pinning an older version is refused.
- **OpenCode (`opencode`)**: resolves the version from `opencode.ai`, selects `-baseline` on x86-64 CPUs without AVX2 (and refuses CPUs without SSE4.2 and POPCNT), downloads the tarball from `registry.npmjs.org`, and verifies SHA-512 SRI integrity from npm metadata.

`kura runner` never updates agent programs automatically while running jobs.
Note that Antigravity's official installer states that `agy` self-updates in the background during regular runs.

For `kura` itself, `kura runner` checks at most once every 24 hours in a detached process when not running in a container, as a development build, from a package manager path, or in an unwritable directory (disable with `kura update --auto off` or `KURA_AUTO_UPDATE=off`).
When a newer `kura` is installed on disk, the runner keeps executing the old binary for running jobs.
Start with your user session using `kura runner autostart on|off|status` (systemd user unit on Linux, LaunchAgent on macOS, Task Scheduler logon task on Windows; see [runner-home.md](runner-home.md)).
Because neither systemd nor launchd exposes its restart policy in the child environment, `kura runner` reports that a restart is due (in logs and `kura runner status`) and exits cleanly to restart when idle only if `KURA_RUNNER_RESTART=1` is set alongside `Restart=always` or `KeepAlive`.

## Pairing and running

### On a machine

1. Create a one-time pairing code in Kura (valid for 10 minutes, usable once).
2. Pair the runner:

   ```sh
   kura runner pair <server-url> <CODE>
   ```

   Pass `--name NAME` before the address to set a custom name (defaults to the hostname).
   HTTP is accepted only for `localhost`, `127.0.0.1`, and `::1`.
3. Check status:

   ```sh
   kura runner status
   ```

4. Start the runner:

   ```sh
   kura runner
   ```

### With containers (several people on one server)

Download `runner/compose.yaml`, `runner/seccomp-bwrap.json`, and `runner/apparmor-kura-runner` for your Kura version into one directory on the server (the same three files are also attached to each GitHub Release as `runner-compose.yaml`, `seccomp-bwrap.json`, and `apparmor-kura-runner`):

```sh
VERSION=2.5.8
mkdir -p kura-runner && cd kura-runner
curl -fsSLO "https://raw.githubusercontent.com/emresimseeek/kura/v${VERSION}/runner/compose.yaml"
curl -fsSLO "https://raw.githubusercontent.com/emresimseeek/kura/v${VERSION}/runner/seccomp-bwrap.json"
curl -fsSLO "https://raw.githubusercontent.com/emresimseeek/kura/v${VERSION}/runner/apparmor-kura-runner"
printf 'KURA_VERSION=%s\n' "$VERSION" > .env
```

On Ubuntu 24.04+, install and load `apparmor-kura-runner` and add `KURA_APPARMOR=kura-runner` to `.env` (see [Container profiles](#container-profiles-runnerseccomp-bwrapjson-runnerapparmor-kura-runner) below).
Give each person one runner service, one optional builder service (needed when `agents_build` is on), separate named volumes, separate bridge networks, and CPU, memory, and PID limits.

From that directory (or pass `-f runner/compose.yaml` from a source clone):

```sh
docker compose run --rm --entrypoint kura runner-alice runner install claude
docker compose run --rm --entrypoint kura runner-alice runner pair <server-url> <CODE>
docker compose up -d runner-alice builder-alice proxy-alice
docker compose exec runner-alice kura runner status
```

Pair before you start the runner: without a pairing it ends at once, and Docker starts it again and again.

A runner on the same server as Kura may be refused by a CDN in front of it; `kura runner pair` then says that something in front of Kura answered.
Let it reach Kura inside the server instead: map the host name of `<server-url>` to the server in the runner service, and let the host firewall pass traffic from the runner's network to the HTTPS port.
The reverse proxy on the server must answer there with a certificate that the runner trusts.

```yaml
services:
  runner-alice:
    extra_hosts:
      - "kura.example.com:host-gateway"
```

If something in front of Kura answers a running runner with `401` or `403` (without a Kura error code), the runner logs that something in front of Kura answered and keeps retrying with pauses growing up to 5 minutes.
Running jobs continue and keep unsent steps on disk.
`proxy_retry_hours` in `runner.json` (default `24`, range `0..8760`; `0` means never give up) limits how long the runner retries without a good answer from Kura.
After that time it records `state/proxy_block.json`, writes once to the log what happened and what to do, and stays running without sending requests so a container restart policy does not loop; `kura runner status` shows the same message.
One good answer from Kura resets the timer, and restarting `kura runner` by hand begins again.

All runner state, clones, installed agent binaries, and sign-in files live inside the single volume mounted at `/data`.
`builder-alice` holds only build copies and toolchain caches in `/work`, connects to `runner-alice` over `/run/kura-build`, and sits only on the internal network `alice-build-net`.
That network has no address on the host (`gateway_mode_ipv4: isolated`), so a build reaches neither the internet nor a service of the server. This needs Docker Engine 28 or newer; an older one refuses to create the network. Without these two options builds run too, but reach everything that listens on all addresses of the server.
`proxy-alice` runs `kura build-proxy` from the same image, mounts `/run/kura-proxy` shared only with `runner-alice`, and bridges `alice-build-net` (`internal: true`) to `alice-build-egress-net`.
No ports are published and no container engine socket is mounted.

A second `kura runner` started with the same token replaces the first one.
If the old process does not opt into finishing (runners before 2.4 omit `finishing` in `POST /runner/poll`), it receives 409 `replaced` and stops its running programs immediately as before.
When the old process sent `finishing: false` (active 2.4+ runner) and was seen within 15 minutes with at least one running job, Kura moves it into the runner's single finishing slot instead of refusing it:

- A process can also enter the finishing slot itself by sending `finishing: true` in `POST /runner/poll` (returning `finishing: true` with empty lists once done, or 409 `replaced` if the instance is not the active or finishing one).
- The active process and the finishing process poll side by side with independent sequences (`poll_seq` and `drain_poll_seq`), and each receives messages, stops, and move orders only for its own jobs (`agent_jobs.instance`). Neither poll declares a job of the other lost.
- New jobs, disk cleanup requests, program checks, worktree actions, and git actions go only to the active process. Worktree and git actions targeting a copy held by a finishing job wait without expiring until that job finishes, then get a fresh 1-hour window. Server-side stops, reassignments, closed pull requests, and access changes keep working-copy ownership on the finishing process until it polls without the job (or is evicted or expired), so the active process waits to start the issue's next job or run actions on that copy.
- `max_jobs`, project `agents_at_once`, agent `at_once`, and one job per issue or talk count both processes together.
- Only one finishing process is kept per runner. If a second active process with running jobs is itself replaced (or starts finishing), the oldest finishing process is added to `old_instances` (receiving 409 `replaced`) and its jobs are re-queued once (or moved to `waiting` if already interrupted once).
- If a finishing process stays silent longer than 15 minutes (`runnerMissingAfter`), Kura adds it to `old_instances` and re-queues its jobs once (or moves them to `waiting` on a second interruption), checked on active polls and by `CheckMissingRunners`.
- While an active process is present, polls from the finishing process update only its own sequence, last-seen timestamp, and version, leaving the active process's metadata and health untouched.
- A newer runner talking to a Kura 2.3.0 server detects the lack of support when `POST /runner/poll` rejects `finishing` with `422 invalid` (`unexpected property`), omits `finishing`, and falls back to legacy replacement behavior.
- When replaced by a newer 2.4+ process on a 2.4+ server, the old runner stops accepting new jobs, disk cleanups, program checks, worktree actions, and git actions, sends `finishing: true` and `free: 0` on subsequent polls, keeps running its own jobs (including follow-up inputs, test rounds, commits, pushes, pull requests, and closing turns) and any already-started worktree or git actions, sends a final empty poll once all work is done, and exits `0`. It still exits immediately on `409 replaced` (for example if evicted by a third process, expired after 15 minutes of silence, or replaced while idle).
- `finish_minutes` in `runner.json` (default `120`, range `0..1440`, overridden by `KURA_RUNNER_FINISH_MINUTES`) limits how long a replaced runner finishes its jobs. It defaults to Kura's default per-job limit (`120` min) so an in-flight job and its test round can finish normally in the same session without leaving an old process alive indefinitely (`0` stops right away on replacement). When the limit expires, the old process behaves like a clean stop: it stops the agents, commits uncommitted work locally without pushing, flushes buffered steps best-effort, sends a final poll with `finishing: true` so the server returns the remaining jobs to the queue immediately, and exits `0`.
- `SIGTERM` or `SIGINT` always stops the runner cleanly right away (even while finishing): it stops the agents, commits uncommitted work locally without pushing, flushes buffered steps best-effort, and sends a final poll within `stop_grace_period` (`30s`). A plain stop without a new process stays as short as before.
- The active runner re-runs `recoverState` every 5 minutes (as well as at startup) so orphaned job results left on disk when a killed or offline old runner exits are flushed before the server's 15-minute missing window expires.

At most one job per issue runs at a time.
On `SIGTERM` or `SIGINT` (both normally and while finishing after replacement), the runner stops active programs, commits uncommitted work locally without pushing, flushes buffered steps best effort, and sends a final poll.

## Signing in without a browser

Sign in directly inside the runner machine or container.
Kura and `kura runner` never read, copy, or send a program's sign-in files.

- **Claude Code**:
  - Run `claude auth login` (or `docker compose -f runner/compose.yaml exec -it runner-alice claude auth login`).
  - Open the printed URL in a browser on another device, sign in, and paste the verification code back into the terminal.
  - For headless servers, `claude setup-token` prints a long-lived `CLAUDE_CODE_OAUTH_TOKEN` after a browser sign-in on another machine. Export `CLAUDE_CODE_OAUTH_TOKEN` in the runner's own environment; `kura runner` forwards it only to the `claude` process, scrubs it from logs/steps/errors, never reads or stores it on disk, and never sends it to the server. `claude auth status --json` sees such a sign-in as signed in (`loggedIn: true` or `authMethod: "oauth_token"`). If `ANTHROPIC_API_KEY` is also set in the host environment it is not forwarded.
- **Codex**:
  - Run `codex login --device-auth`.
  - Open the printed URL in a browser on another device and enter the one-time code.
  - Alternatively, pipe a key via stdin: `codex login --with-api-key` or `codex login --with-access-token`.
- **Antigravity**:
  - Run `agy login --no-browser`.
  - Open the printed URL in a browser on another device and paste the authorization code back into the terminal.
  - Check status with `agy login --status`.
- **OpenCode**:
  - Run `opencode auth login` for an interactive provider picker, or `opencode auth login <target> --method <id> --answer key=value`.
  - List saved accounts with `opencode auth list --standalone`.
  - See `opencode auth --help` for `logout`, `switch`, `export`, and `import`.

`kura runner status` checks installed programs and sign-in state without spending model tokens.
When a program is installed and signed in, the runner also reads its available models without spending model tokens (Claude Code `stream-json` `initialize` control handshake, Codex app-server `model/list`, Antigravity `agy models`, OpenCode `opencode models --standalone`) and reports them with the program status (up to 200 entries, refreshed on the same sign-in check schedule rather than on every poll). An empty or broken model answer never marks the program as signed out.
While running, no restart is needed after signing in (including inside a container via `docker compose exec`).
While any installed program is signed out, the runner watches for a change every few seconds—checking only file modification time and size without opening sign-in files, or running that program's own light status command where a system keychain may hold the sign-in—and runs the full check as soon as it sees a sign-in.
You can also choose **Check again** on the Runners page in Kura, which shows when the runner last checked.
Otherwise, the runner re-checks after any `signed_out` job end, every 10 minutes (with jitter) while a program is not installed or signed out, and every 6 hours when all programs are signed in.

## Folders

The runner uses `KURA_RUNNER_DIR` when set (in the container: `/data/runner`), otherwise `<user config directory>/kura/runner`:

- `runner.json` (mode `0600`): server address, runner token, name, runner ID (`runner_id`), optional `build_socket` (overrides `KURA_BUILD_SOCKET`), and local limits (`disk_limit_gb`, `worktree_days`, `build_disk_limit_gb`, `build_copy_hours`, `min_free_gb`, `proxy_retry_hours`, `finish_minutes`).
- `repos/<name>.git`: bare clones owned by the runner; agent working copies never link to them.
- `work/<KEY>-<id12>`: standalone git clone of the job branch with no remote configured, named by the issue key and the last 12 characters of the issue ID (talks use `talk-<id12>`; numbered retries append `-2`, `-3`, ...; review jobs append `-review`; unpushed folders moved aside because their identity record was missing or mismatched append `-old-<hex>`). The server and web interface show the issue key, never the folder name.
- `jobs/<id>` (mode `0700`): per-job private directory removed when the job ends.
- `state/`: non-secret job state, worktree cleanup index, `worktree-meta/` identity records binding each working copy folder to its issue ID, repository, and branch (mode `0600`), `locks/` advisory lock files, `copy-owners/` live build-copy ownership markers (mode `0600`), per-project program session folders (`state/sessions/<project>/<program>/`), and bounded offline step spool files (mode `0600`).
- `sync/`: shared `.empty-home` and `snap-idx/` snapshot indexes, plus per-process `run-<instance>/` directories holding temporary isolated bare repositories, pack staging directories, and index files used for commits, merges, and token-bearing fetch/push.

In the container, `HOME=/data` places installed binaries in `/data/.local/bin`, Codex packages in `/data/.local/share/kura-runner`, and program sign-in files under `/data/.claude*`, `/data/.codex`, `/data/.gemini`, and `/data/.local/share/opencode` (or `/data/.config/opencode`).

### Sharing one runner folder between two processes

Two `kura runner` processes may share one runner directory without disturbing each other's active work.
Coordination uses OS advisory file locks under `state/locks/` (`flock` on Unix, `LockFileEx` on Windows), which the kernel releases automatically when a process exits or is killed (including `kill -9`).
Process IDs are never used as ownership proof because separate containers have separate PID namespaces.

- **What each process owns exclusively**:
  - Its process lock (`proc-<hash>.lock`) and temporary sync subfolder `sync/run-<instance>/` (`fetch-*`, `push-*`, `follow-*`, `pack-*`, `idx-*`).
  - Each active, finalizing, or flushing job's lock (`job-<hash>.lock`), directory `jobs/<id>/` (including `build.sock`, `builds/`, `browser/`, and `tmp/`), saved state `state/<id>.json`, and step spool `state/<id>.spool`.
  - Each active job's issue lock (`issue-<hash>.lock`) and worktree lock (`wt-<hash>.lock`), plus its build-copy lock (`copy-<hash>.lock`) paired with `state/copy-owners/<hash>.json`.
- **What both processes share safely**:
  - `repos/<name>.git` and `sync/snap-idx/`: short-lived striped operation locks (`repo-op-00..63.lock` and `wt-op-00..63.lock`, always locked worktree before repo) serialize git commands and snapshot indexes across processes.
  - Shared repository use, project sessions, and Codex version folders: active jobs hold shared locks (`repo-use-<hash>.lock`, `proj-<hash>.lock`, `codex-pending.lock`, and `codex-<hash>.lock`); `gcIdleRepos`, `cleanupSessions`, and `pruneCodexPackages` skip anything whose exclusive non-blocking lock fails.
  - Shared JSON state files (`worktrees.json`, `build_copies.json`, `disk_settings.json`, `repo_gc.json`): every change reads, updates only its own entries, and writes atomically under its lock (`state-worktrees.lock`, `state-build-copies.lock`, `state-disk-settings.lock`, `state-repo-gc.lock`).
  - Build and browser slots: `build-slots/slot-0..7.lock` (under `build-dispatch.lock`) and `browser-slots/slot-0..7.lock` (under `browser-dispatch.lock`) enforce `build_places` and `KURA_BROWSERS` across both processes together. All slots are counted before taking one, so lowering a limit waits until excess slots finish.
  - Builder `busyCopies` snapshots include every live entry in `state/copy-owners/` so neither process hides the other's copies from builder cleanup or removes them during `reconcileCopies`.
  - Startup `cleanTempDirs` and `recoverState` leave alone every folder, state file, and spool whose owner lock is held; anything without a living owner is cleaned or recovered as before.
- **Sockets, ports, and browsers**:
  - The runner itself opens no listening TCP port. Per-job `jobs/<id>/build.sock` sockets sit inside each locked job directory and cannot collide.
  - Both processes dial the shared `build_socket` and `build_proxy_socket` per RPC, which handle concurrent connections.
  - Apps launched by `start_app` share the builder's loopback and `appSem` (`MaxConcurrentApps = 8`); the builder refuses already-taken ports. Browsers share both `browser-slots` (for `KURA_BROWSERS`) and the builder's `browserSem` (`MaxConcurrentBrowsers = 8`).
- **Filesystem requirements**:
  - On Linux, `flock` works across two containers sharing one local volume (`ext4`, `xfs`, `btrfs`) because both map the same host kernel inode; dynamic owner lock files are opened and unlinked only under the permanent `owner-table.lock` so inodes never change out from under a contender.
  - Do not share a runner folder over NFS, SMB/CIFS, FUSE, or Docker Desktop VirtioFS on macOS if you rely on immediate lock release across containers after `kill -9`, as virtualized or network filesystems may lag or drop advisory lock semantics.
  - On native macOS (`flock`) and Windows (`LockFileEx`), locks are released automatically when the process terminates.

## Disk limit and cleanup

Limits can be set in `runner.json` (and overridden by the settings of the runner in Kura, kept in `state/disk_settings.json` for offline periods):

- `disk_limit_gb` (default `20`, range `1..1000`, GiB): limit for `KURA_RUNNER_DIR`.
- `worktree_days` (default `3`, range `1..365`): age limit for clean worktrees of finished issues.
- `build_disk_limit_gb` (default `15`, range `1..1000`, GiB): limit for the builder volume `/work`. Measured by allocated blocks (`st_blocks * 512`) with hard links counted once.
- `build_copy_hours` (default `24`, range `1..8760`): age limit for build copies in `/work/projects/<project-id>/builds/<key>`, tracked by build start/end time outside the copy.
- `min_free_gb` (default `5`, range `1..500`, GiB): free-space guard floor. When unset, small disks use `min(5 GiB, 10% of total disk)`.

These limits apply per person. On a shared host, two people with the defaults can use `2 x (20 + 15) = 70 GB` across their runner and builder volumes, plus container images, installed binaries in `/data/.local`, and logs.

What is cleaned and when:

- **Runner folder** (startup, after each job, and when low on space): clean worktrees of finished issues older than `worktree_days` and inactive per-project session folders under `state/sessions/` older than `worktree_days`, then oldest first until under `disk_limit_gb`. Old Codex package directories under `$XDG_DATA_HOME/kura-runner/codex/` are pruned while keeping the current symlink target and any version used by a running job. Bare repositories run `git gc --prune=2.weeks.ago` at most once every 24 hours per repository when no job or fetch holds them (low priority, isolated git environment, time-limited, and only after verifying no worktree links to the bare repo).
- **Builder volume** (`/work`, every 60 s, before a build if over limit or low on space, and on cleanup requests): expired copies older than `build_copy_hours` are removed even below the limit. When usage across all projects exceeds `build_disk_limit_gb`, it cleans down to 80% in order: leftovers in `/work/tmp` and `/work/projects/<project-id>/tmp` belonging to no running build, build copies of finished issues (oldest last use first), idle copies of issues with active jobs (oldest last use first), caches of idle projects oldest-used project first (`.cache/go-build`, `.cache/cargo/registry/src`, `.cache/cargo/git/checkouts`, `.cache/npm`, `.cache/pip`, `.cache/uv`, the stores of pnpm, Bun, Gradle and Maven, then `.cache/go/pkg/mod` with chmod before delete and `.cache/cargo/registry/cache`, then `.cache/mise`, `.local/share/mise/downloads` and everything else in `.cache` except `go` and `cargo`), and finally installed `mise` tools unused for 30 days in idle projects. Caches and `mise` tools of a project are never removed below the limit (except `cleanAll` or low free space) and never while a build, kept app (`start_app`), or open browser of that project runs; only running and starting builds hold back new builds until cache cleanup finishes (a project busy only because of a kept app or open browser keeps its caches until the app or browser ends without holding back other builds). While a build is held back for disk cleanup or copy removal, `build_wait`, `build_queue`, and `build_output` report why.
- **Leftovers of merged work**: when the issue is done, the pull request of the branch is merged, none is open and no job of the issue waits or runs, Kura orders the runner to remove the copy with its uncommitted changes and unpushed commits. It does so `worktree_days` (as set in Kura, else 3) after the last of these: done, merged, last job ended. Until then the page of the runner shows the day, and the owner can push it or remove it at once. Such copies raise no notice and are not in "needs you"; the agents of the issue were told of late commits when the pull request was merged. A removal that failed is ordered again after 24 hours.
- **What the runner never deletes without such an order**: worktrees with uncommitted changes, tampered metadata, or unpushed commits (commits whose changes the default branch holds already, for example after a squash merge under other commits, do not count; the runner keeps the others, records their reason, byte size, and unpushed commit count, and reports up to 50 entries in `unpushed_worktrees`; from Kura, the owner can discard or push them when no job of the issue is active). Their build copies are still removed like any other copy because a build copy can always be rebuilt from the worktree. Worktrees and build copies of running jobs or running builds are never touched.
- **Low-space pause and active guard**: when free space falls below `min_free_gb`, the runner pauses new jobs (`free: 0`, `disk_low: true`), removes all clean worktrees of finished issues whatever their age, asks the builder to make room, and resumes automatically at `min_free_gb + 1 GiB` (smaller margin on tiny disks) to avoid flapping. On the builder, a build fails before starting if free space remains below `min_free_gb` after cleanup. While running, free space is checked every 2 s (`statfs`): dropping below half of `min_free_gb`, or a volume walk exceeding twice `build_disk_limit_gb`, stops the build's process group, fails the build with the free-space error, and removes its build copy.
- **Cost**: the first build after a copy or cache cleanup is slower because the runner sends a full sync, `build_setup` runs again, and dependencies/build artifacts are downloaded or compiled again.
- **Status**: `kura runner status` prints runner disk used/limit, builds disk used/limit, and free space/minimum.

In the container, `KURA_RUNNER_DIR` is `/data/runner`; installed binaries in `/data/.local` are outside `disk_limit_gb`. `runner/compose.yaml` configures `json-file` log rotation (`max-size: "10m"`, `max-file: "3"`) on runner and builder containers. After updating container images, remove old unused images with:

```sh
docker image prune
```

## Updating

### With containers

The first update that lets an old runner finish its jobs while the new one takes new work is from **2.4.0 to a later version**.
A **2.3.0** runner holds no advisory locks under `state/locks/` and does not send `finishing`; starting a 2.4.0 container beside a running 2.3.0 container would clean its job folders and recover its active state files.
For **2.3.0 to 2.4.0**, stop the old runner first:

```sh
docker compose stop runner-alice
docker compose pull runner-alice builder-alice proxy-alice
docker compose up -d runner-alice builder-alice proxy-alice
docker image prune
```

Starting with **2.4.0 to a later version**, update a runner without interrupting its running jobs or test rounds by starting the new container before the old one exits (drop `-f runner/compose.yaml` when running from the folder where you downloaded `compose.yaml`):

```sh
# 1. Record the single running runner container ID (check that only one exists).
OLD=$(docker compose ps -q runner-alice)
test "$(printf '%s\n' "$OLD" | grep -c .)" -eq 1

# 2. Set the new KURA_VERSION in .env and pull the new images.
docker compose pull runner-alice builder-alice proxy-alice

# 3. Disable restart on the old container BEFORE starting the new one.
#    With restart: unless-stopped, Docker would restart the old container when
#    it exits 0 after finishing, creating a new instance that pushes out the new runner.
docker update --restart=no "$OLD"

# 4. Start the new runner container beside the old one without recreating the
#    old runner, builder-alice, or proxy-alice.
#    Do not send SIGTERM to $OLD (SIGTERM stops finishing jobs right away).
docker compose up -d --no-deps --no-recreate --scale runner-alice=2 runner-alice

# 5. Wait until the old container finishes its jobs (or hits KURA_RUNNER_FINISH_MINUTES,
#    default 120) and exits 0, then remove it.
docker wait "$OLD"
docker rm "$OLD"
docker image prune
```

The Runners page in Kura shows the old process (its version and running job count) while it finishes.
Both containers share `/data`, `/run/kura-build/build.sock`, and `/run/kura-proxy/proxy.sock`, and enforce `build_places` and `KURA_BROWSERS` together through `state/locks/`.
While finishing, `stop_grace_period: 30s` does not interrupt `$OLD` because the update commands never send `SIGTERM` to it; if you do run `docker stop "$OLD"` (or the host reboots), `SIGTERM` stops its agents, saves uncommitted work in a local commit, flushes steps best-effort, and returns remaining jobs to the queue within 30 seconds.

**Updating `builder-alice` and `proxy-alice`:** step 4 intentionally keeps `builder-alice` and `proxy-alice` running untouched (`--no-deps`).
Recreating `builder-alice` while the old runner finishes would cancel all running builds, apps, and browsers (`Run` in `internal/buildworker/worker.go`) and unlink `/run/kura-build/build.sock`, and two builder containers sharing `/work` have no cross-process locks on build copies or temp directories.
Recreating `proxy-alice` would likewise drop active build tunnels and replace `/run/kura-proxy/proxy.sock`.
While `buildproto` and `buildproxy` protocol versions stay compatible, the new runner uses the running builder and proxy immediately and any test round of the old runner survives intact.
To apply a new `kura-builder` image (after `$OLD` has exited, or when release notes change the build protocol), pause `runner-alice` in Kura so no new jobs or builds start, wait until no builds are running, recreate them, and unpause:

```sh
docker compose up -d --no-deps builder-alice proxy-alice
```

If you need to abort a finishing container early, run `docker stop "$OLD"` and then `docker rm "$OLD"`; it commits uncommitted work locally and returns its remaining jobs to the queue immediately.

### Update an agent program

```sh
docker compose -f runner/compose.yaml stop runner-alice
docker compose -f runner/compose.yaml run --rm --entrypoint kura runner-alice runner install claude
docker compose -f runner/compose.yaml up -d runner-alice
```

Pass `--version VERSION` to move to a specific release.
Single binaries are replaced atomically by rename; Codex extracts to a new version directory and swaps the symlink atomically.

### Without containers

A service manager (systemd, launchd, or Task Scheduler) runs only one `kura runner` process at a time, so the runner keeps its existing idle-restart behavior (`maybeUpdateAndRestart`): when a newer `kura` binary is installed on disk, it keeps running the old binary for active jobs, reports `restart_due` in logs and `kura runner status`, and exits cleanly when idle only if `KURA_RUNNER_RESTART=1` is set alongside `Restart=always` or `KeepAlive`.
To update by hand, replace the `kura` binary and restart `kura runner` once idle.

## Moving to another machine

1. Stop the old runner (`docker compose -f runner/compose.yaml stop runner-alice` or `SIGTERM`).
2. Copy the `/data` volume (or `KURA_RUNNER_DIR` and your program config folders) over an encrypted channel. Keep owner `65532:65532` and mode `0700` on `/data`, and mode `0600` on `runner.json`.
3. Start the runner on the new machine. Do not run both copies at the same time; the second replaces the first.
4. Run `kura runner status` to verify pairing and sign-ins. Sign in again if a program rejects credentials moved between hosts.

Alternatively, skip copying `runner.json`, delete the old runner in Kura, and pair a new one.

## Removal

1. Stop and remove the container: `docker compose -f runner/compose.yaml rm -s -f runner-alice`.
2. Delete the runner in Kura so its token is revoked and running jobs move to `waiting`.
3. Optionally log out of each program before deleting the volume.
4. Remove the volume and network: `docker volume rm kura-runners_alice-data` and `docker network rm kura-runners_alice-net`.

## Security and limits of protection

### What the container protects from

- One container, fixed non-root UID/GID (`65532:65532`), volume, bridge network, and CPU/memory/PID limit per person.
- Read-only root filesystem with a size-limited `tmpfs` at `/tmp`.
- `cap_drop: [ALL]`, `no-new-privileges:true`, no published ports, no container engine socket.
- Separate bridge networks block container-to-container traffic between people on default Docker networking.
- `test/runner-walls.sh` brings up the six containers of `runner/compose.yaml` for two people and tries from one to reach files, sign-ins, sockets, ports, the build proxy and processes of the other. Run it with `KURA_VERSION=<version>` on your server when you want to see it there.
- Hard `SIGKILL` leaves no orphaned agent processes once the container stops.

When the server decides to fall back to another program on the same runner after `limit` or `signed_out`, the runner sends up to 4 KB of scrubbed trailing messages (`last_messages`) in `/runner/jobs/{id}/end`, leaves the worktree and any unpushed commits in place, and runs the next attempt of the same job in a fresh session in that same worktree. The runner itself never chooses a fallback program.

### What the container does not protect from

- The server administrator (root on the host) can read every volume, including `runner.json` and every program's sign-in files. Whoever signs in on the server of somebody else hands over the account that way, which the terms of a provider may forbid: read them first, or let each person run the runner on an own machine ([runner-home.md](runner-home.md)).
- Inside a container on Linux, every agent program launch runs inside an outer `bubblewrap` wall (below). However, an agent runs as the same OS UID (`65532`) as the runner, so what stays shared (for example its own sign-in files and `opencode.db`) remains readable to that program.
- On a personal macOS machine (or other non-Linux systems) there is no outer `bubblewrap` wall: an agent can read what the user can read, except what the program itself hides. A Linux server running the hardened container is the closed setup.
- Separate bridge networks do not block outbound access of the runner container to host services, private RFC1918 ranges, or cloud metadata endpoints. Add host firewall rules allowing only outbound HTTPS (443) to public addresses if needed.
- On hosts with Docker `iptables` disabled, separate bridge networks do not isolate containers from each other.

### Outer bubblewrap wall on Linux and programs' own sandboxes

On Linux, every start of all four agent programs (jobs, talks, brain turns, and short `Check` / `opencode debug config` runs) is wrapped in one outer `bubblewrap` process with `--unshare-user --unshare-pid --unshare-ipc --ro-bind / / --dev-bind /dev /dev --proc /proc --die-with-parent --info-fd <fd>`. The programs' own sandboxes stay enabled and run nested inside it:

- **What the outer wall isolates**:
  - The root filesystem is mounted read-only (`--ro-bind / /`), so programs cannot modify `/etc`, `/usr`, installed binaries, or paths outside their writable mounts.
  - Each job gets a private per-project home at `<runner dir>/state/sessions/<project>/home` bound read-write over the real `$HOME` (while `HOME` keeps its value), so caches stay per project and expire with `worktree_days`. `Check` runs get an empty `tmpfs` home. Bound read-only back into the private home are `~/.local/bin`, `~/.local/lib`, `~/.local/share/kura-runner`, `~/.local/share/claude`, `~/.local/share/mise`, and the resolved program binary/target.
  - `KURA_RUNNER_DIR` is replaced with an empty `tmpfs`. Only the job's working copy (`work/<key>` or `jobs/<id>/work` read-write), an optional borrowed bare repository (read-only; standalone clones today borrow none), and the exact per-job files needed (`mcp.json`, `settings.json`, `instructions.txt`, `build.sock`, and any binary inside the runner dir or temp dir) are bound back in. `runner.json`, `state/`, other working copies, other projects' private homes, `repos/`, and `sync/` stay hidden.
  - The other three programs' directories and host credential paths outside `$HOME` are covered when they exist (`--tmpfs` for dirs, `--ro-bind /dev/null` for files; paths inside the real `$HOME` are already absent from the private home). Missing paths outside the running program's own folder are never created; symlinks are resolved so both link and target are closed.
  - `/tmp` (and `/var/tmp` when it is a separate directory) is isolated per job using `<jobDir>/tmp` (or an empty `tmpfs` for `Check` runs).
  - Self-updates are disabled via documented environment/config flags (`DISABLE_AUTOUPDATER=1`, `check_for_update_on_startup: false`, `OPENCODE_DISABLE_AUTOUPDATE=1`, `AGY_CLI_DISABLE_AUTO_UPDATE=true`).
- **What stays shared across projects**: Only the running program's own sign-in files (so token refreshes by rename persist on the shared home), and for OpenCode v2 `opencode.db` together with its session transcripts. When a worktree is removed, the runner removes the recorded session transcripts for Claude Code, Codex (`rollout-*-<session>.jsonl[.zst]`), and Antigravity (`brain/` and `conversations/`), never touching sign-in files or shared SQLite databases. OpenCode transcripts stay in `opencode.db` because credentials live in the same file.
- **Per-project session isolation and read-only config locking**: `<runner dir>/state/sessions/<project>/<program>/` is bound over each program's session and history paths, while executable/config/hook/skill/plugin/rule/command/instruction paths inside the program's own folder are bound read-only (created empty first if missing—empty dir, empty file, or `{}` for JSON—so an agent cannot create them):
  - **Claude Code**: writable per-project `projects`, `todos`, `file-history`, `shell-snapshots`, `session-env`, `plans`, `tasks`, `debug`, `paste-cache`, `ide`, `history.jsonl` (if present), and a per-project `~/.claude.json` copy seeded from the real file at each start (without following symlinks) and never written back. Read-only: `settings.json`, `settings.local.json`, `.mcp.json`, `keybindings.json`, `remote-settings.json`, `policy-limits.json`, `policy-limits.json.stamp.json`, `CLAUDE.md`, `CLAUDE.local.md`, `skills`, `commands`, `agents`, `plugins`, `hooks`, `output-styles`, `rules`, `local`, `workflows`.
  - **Codex**: writable per-project `sessions`, `archived_sessions`, `log`, `memories`, `shell_snapshots`, `tmp`, `models_cache.json`, initial and existing `state_*.sqlite*` / `thread_history_*.sqlite*` / `logs_*.sqlite*` / `goals_*.sqlite*` / `memories_*.sqlite*` / `queue_*.sqlite*` files, and existing `history.jsonl` / `session_index.jsonl`. Read-only: `.env`, `config.toml`, `*.config.toml`, `AGENTS.md`, `AGENTS.override.md`, `hooks.json`, `requirements.toml`, `managed_config.toml`, `rules`, `skills`, `prompts`, `plugins`, `managed`, `agents`, `hooks`, `packages`, `environments`.
  - **Antigravity**: writable per-project `brain`, `conversations`, and existing `history.jsonl` under all four subroots (`~/.gemini/antigravity-acp`, `antigravity-cli`, `antigravity`, `antigravity-ide`). Read-only: `GEMINI.md`, `AGENTS.md`, `settings.json`, `trustedFolders.json`, `skills`, `plugins`, `extensions`, `policies`, `hooks`, `commands`, `config/` (`mcp_config.json`, `skills`, `plugins`, `extensions`, `policies`), and per-subroot `settings.json`, `mcp_config.json`, `trustedFolders.json`, `GEMINI.md`, `AGENTS.md`, `skills`, `plugins`, `extensions`, `policies`, `hooks`, `commands`, `updater`.
  - **OpenCode**: writable per-project `storage`, `log`, `repos`, and `$XDG_STATE_HOME/opencode`. Read-only: whole `~/.config/opencode` (and `$XDG_CONFIG_HOME/opencode`), `~/.opencode`, and `opencode/bin`.
  - Symlinks found below a program's own folder at any locked config or session path are never followed or resolved; the runner refuses to start and reports which path must be a real file or directory.
- **Stopping**: on Linux the program runs inside its own PID namespace. On graceful stop, the runner reads `bwrap`'s `--info-fd` `child-pid` (namespace init) and sends `SIGTERM` to its verified child(ren) from `/proc/<pid>/task/<pid>/children` so the program gets its grace period; after grace (or on hard stop) the runner kills the outer `bwrap` process group, tearing down the PID namespace including `setsid` children.
- **Programs' own sandboxes**:
  - **OpenCode**: has no inner OS sandbox for shell commands. On Linux, the outer `bubblewrap` wall hides runner and other programs' files, mounts root read-only with a private per-project home, and the container isolates commands and outbound network.
  - **Claude Code**: requires `bubblewrap` and `socat` (installed in the image), and the runner keeps `failIfUnavailable: true` (never disables it or enables `enableWeakerNestedSandbox`). On both Linux and macOS, `settings.json` sets `sandbox.filesystem.denyRead` for `KURA_RUNNER_DIR` (with `allowRead` for the working copy and job files), other programs' directories, and the shared secret list, plus matching `permissions.deny` `Read(...)` rules (targeting runner internals and sibling copies so built-in `Read` keeps working inside the working copy).
  - **Codex**: uses `bubblewrap` and `seccomp` (`workspace-write`). On macOS, Codex permission profiles (`default_permissions` / `[permissions.<id>.filesystem]`) are not enabled because they conflict with `sandbox`/`sandboxPolicy` and any user `sandbox_mode` in `~/.codex/config.toml`, and their `app-server` behavior was not verified live here.
  - **Antigravity**: launched with `--sandbox`. `runner/seccomp-bwrap.json` allows `sethostname(2)` without requiring `CAP_SYS_ADMIN` (leaving `setdomainname(2)` gated on `CAP_SYS_ADMIN`). The Linux kernel checks `CAP_SYS_ADMIN` in the user namespace that owns the UTS namespace (`sethostname(2)`), so with `cap_drop: [ALL]` it only works in a namespace that the sandbox made for itself and cannot change the container's own hostname. Runners still using an older copy of `runner/seccomp-bwrap.json` deny `sethostname(2)` with `EPERM`, stopping Antigravity's `run_command` sandbox (`sandbox setup: sethostname: operation not permitted`); the runner detects this condition, tells the operator in the log and `kura runner status` to take the new `runner/seccomp-bwrap.json`, and prepends a short notice to the job prompt telling the agent that `run_command` (and `git log`/`git status`/`git grep`, since `run_build` has no `.git`) is unavailable and naming the tools that work instead. Live behavior of signed-in `agy acp --sandbox` inside this image was not tested here.
- **Non-Linux stopping (macOS)**: without an outer PID namespace, the runner snapshots descendants by PPID (with start times via `ps`) before signaling `SIGTERM` and kills surviving descendants alongside the process group on stop. A process that detached and was reparented to PID 1 *before* stop was called stays open on macOS.

At startup and in `kura runner status`, the runner probes `bubblewrap` once on Linux with the same flags used for jobs, including `--ro-bind / /`, `--tmpfs` hiding, `--info-fd`, and a nested `bwrap` (`--unshare-user --unshare-pid --unshare-net --unshare-ipc --unshare-uts --ro-bind / / --dev /dev --proc /proc --tmpfs /tmp --die-with-parent --new-session -- /bin/true`), and reports `sandbox_ok` and `sandbox_detail` for all four programs. When that probe succeeds, it also tests `--hostname kura-probe` in the nested `bwrap` to detect older copies of `runner/seccomp-bwrap.json` that block `sethostname(2)`, without setting `sandbox_ok: false` (Claude Code, Codex, and OpenCode do not need `sethostname`, while Antigravity keeps running with a note in the log and `sandbox_detail` to take the new `runner/seccomp-bwrap.json`, and a notice at the start of each job prompt). On Linux without a working `bwrap`, all four programs fail closed (`sandbox_ok: false`, `wait_cause: "sandbox"`), and `Check` refuses to execute program binaries outside `bwrap`.

Queued unhanded jobs expose live `wait_cause` values (`runner_paused`, `runner_away`, `quiet_hours`, `project_full`, `agent_full`, `runner_full`) with human-readable counts in `detail` when shown in the API and UI. When an issue is reassigned or unassigned, waiting and queued unhanded non-`review` jobs of the old agent (whatever their reason) are canceled with `Given to somebody else` instead of starting (including concurrently before `handoffJob` locks the issue for assignee-bound reasons); unread `message`, `agent_message`, and `pr_comment` inputs move once to the next agent's open job with author, order, and outside marks intact, while `review` jobs and project chats stay.

#### Container profiles (`runner/seccomp-bwrap.json`, `runner/apparmor-kura-runner`)

Both profiles keep `cap_drop: [ALL]`, `no-new-privileges:true`, `read_only: true`, non-root UID `65532:65532`, no `--privileged`, no `SYS_ADMIN`, and no `seccomp=unconfined`.

- **`runner/seccomp-bwrap.json`**: Docker's `moby/profiles` default allowlist plus seven syscalls required by `bubblewrap` and nested sandboxes: `clone`, `unshare`, `mount`, `mount_setattr` (used by `bubblewrap` 0.13+), `umount2`, `pivot_root`, and `sethostname` (moved out of the `CAP_SYS_ADMIN` rule; `setdomainname` stays gated on `CAP_SYS_ADMIN`). Dropping any one of the first six causes `bwrap` to fail (`clone`: namespace creation denied; `unshare`: user ns denied; `mount`: make `/` slave denied; `mount_setattr`: bind-mount attributes denied on 0.13+; `umount2`: unmount old root denied; `pivot_root`: denied); dropping `sethostname` breaks `bwrap --hostname` and Antigravity's `--sandbox`.
- **Safety cost of seccomp additions**: enlarges the kernel syscall surface accessible inside the container to unprivileged user/mount namespaces, private mount/pivot operations, and `sethostname`. Historical Linux kernel bugs in user namespaces and filesystems become reachable from an unprivileged container process. Without `CAP_SYS_ADMIN` in the container's initial user namespace, those mounts cannot alter the container's root mount namespace, and `sethostname(2)` checks `CAP_SYS_ADMIN` in the user namespace owning the UTS namespace so it cannot alter the container's own hostname.
- **Docker `/proc` masking blocker (measured on Docker 29.10.2, `linux/arm64`)**: even with `runner/seccomp-bwrap.json`, `bwrap --proc /proc` fails with `bwrap: Can't mount proc on /proc: Operation not permitted`. Docker over-mounts `/proc/bus`, `/proc/fs`, `/proc/irq`, `/proc/sys`, `/proc/sysrq-trigger`, `/proc/interrupts`, `/proc/kcore`, `/proc/keys`, `/proc/scsi`, and `/proc/timer_list`; Linux forbids mounting a fresh `procfs` inside a user namespace while child submounts of `/proc` are locked (`mnt_already_visible`). It only succeeds when combined with `--security-opt systempaths=unconfined`, which `runner/compose.yaml` sets for the runner container only (never for the builder), because without it Claude Code and Codex cannot start their own sandbox there. The cost is a weaker outer wall. Under `systempaths=unconfined` as UID `65532` without AppArmor, reads of `/proc/kcore`, `/proc/timer_list`, and `/proc/sysrq-trigger` and writes to `/proc/kcore`, `/proc/sysrq-trigger`, and `/proc/sys/kernel/core_pattern` stayed blocked, while `/proc/keys`, `/proc/interrupts`, and `/proc/sys/kernel/core_pattern` became readable.
- **`runner/apparmor-kura-runner`** (Ubuntu 24.04+, tested on kernel 6.8): named ABI 4.0 profile derived from Docker's `docker-default` template. Grants `network unix,`, `userns,`, `pivot_root,`, `umount,`, and narrow `mount` and `remount` rules (`proc`, `tmpfs`, `devpts`, bind, rbind, rslave, rprivate, each also with the `silent` flag that `bubblewrap` sets) only to containers launched with `apparmor:kura-runner` instead of changing host-wide `kernel.apparmor_restrict_unprivileged_userns`. Keeps explicit denies for `/proc/kcore`, `/proc/keys`, `/proc/timer_list`, `/proc/interrupts`, `/proc/sysrq-trigger`, `/proc/sys/kernel/*` writes, and `/sys/firmware/**`.

To enable and test on a Linux host:

```sh
# Ubuntu 24.04+ only (load the named AppArmor profile; do not change host sysctls):
sudo install -m 0644 runner/apparmor-kura-runner /etc/apparmor.d/kura-runner
sudo apparmor_parser -r /etc/apparmor.d/kura-runner

# runner/compose.yaml sets seccomp and systempaths. On Ubuntu 24.04+ also put KURA_APPARMOR=kura-runner into .env. Verify:
docker run --rm --entrypoint /bin/sh --user 65532:65532 --read-only \
  --tmpfs /tmp:size=64m,mode=1777,nosuid,nodev \
  --cap-drop ALL --security-opt no-new-privileges:true \
  --security-opt seccomp=./runner/seccomp-bwrap.json \
  --security-opt apparmor=kura-runner \
  --security-opt systempaths=unconfined \
  ghcr.io/emresimseeek/kura-runner:$KURA_VERSION -c \
  'bwrap --unshare-user --unshare-pid --unshare-net --unshare-ipc --unshare-uts --ro-bind / / --dev /dev --proc /proc --tmpfs /tmp --die-with-parent --new-session -- /bin/sh -c "cat /proc/net/dev"'
```

Without a container, newer Ubuntu versions (seen on 26.04) load a profile of their own, `/etc/apparmor.d/bwrap-userns-restrict`, that forbids a sandbox inside a sandbox, so no job starts and `kura runner status` says that the sandbox is unavailable. Run the runner in the container there. Unloading that profile also works, but then every program on the machine that uses `bubblewrap` loses this protection.

On an Ubuntu host, verify with `sudo aa-status | grep kura-runner` and `sudo dmesg | grep apparmor | tail` that `kura-runner` is enforced, that `bwrap` runs and masks `runner.json`, that `/proc/keys`, `/proc/timer_list`, `/proc/interrupts`, and `/proc/kcore` are denied inside the container, and that `kura runner status` reports `sandbox: ok` for Claude Code and Codex.

### Runner protections

- Outward HTTPS only; redirects are refused on API and git requests so tokens never follow redirects to another host.
- Git runs with minimal environment, system and global config disabled, `core.hooksPath` disabled, `fsmonitor` disabled, attributes and filter programs disabled, submodule recursion disabled, `fsckObjects` enabled, and `GIT_CONFIG_COUNT` overriding repository-local config.
- The runner never runs `git` with an agent working copy's `.git` directory as its git directory. Origin stripping removes `[remote "origin"]`, `refs/remotes`, and `FETCH_HEAD` through `os.Root`. Default-branch refreshes pack needed objects from the runner's own bare repository with `git pack-objects`, copy `.pack`/`.rev`/`.idx` into `.git/objects/pack`, and write `refs/heads/<default>` atomically through `os.Root`.
- Every write, rename, mkdir, symlink creation, removal, and conflict-marker read inside a working copy goes through one `os.Root` handle for that working copy (with `O_NOFOLLOW` on Unix reads and `fchmod` on open file descriptors). Symlinks stored by git remain symlinks and are never followed outside the working copy.
- `Prepare` never reuses a folder whose record in `state/worktree-meta/` is missing or names another repository (GitHub ID when provided, else repository name), issue ID, or branch; unpushed or unrecorded folders are moved aside to `<key>-old-<hex>` and stay reported as unpushed, while clean folders are removed and cloned again. `CommitTurn`, `ResetWorktree`, `Integrate`, and `ReopenExistingFor` verify the same identity record. Renamed project keys keep matching by issue ID and branch.
- Agents do not commit. After each turn (and locally on stop or timeout, without pushing), the runner stages all non-ignored files from the working copy using its own bare repository and temporary index, ignoring `.git`. Changes become one commit on top of the job branch with the setup's `git_name` (else the agent's name) and `git_email`. When the setup has no `git_email` and the repository is connected through a GitHub App, the server looks up `<slug>[bot]` once (`GET /users/{slug}[bot]`), stores the bot user ID on the account, and supplies `<user id>+<slug>[bot]@users.noreply.github.com` (outside database transactions; a failed lookup never blocks or delays a job beyond 2 s and is retried after 5 minutes). Trailer lines (`Co-authored-by:`, `Signed-off-by:`, `Generated with`, `Made-by:`, `Assisted-by:`, `Reviewed-by:`), email addresses, and agent-maker links written by the agent are stripped or rejected. When `projects.agents_coauthor` is on, the runner appends one `Co-authored-by:` line after a blank line at the end of single-parent commits (never on merge commits of the runner): `Co-authored-by: Claude Code <noreply@anthropic.com>` for Claude Code and `Co-authored-by: Codex <noreply@openai.com>` for Codex. No line is added for Antigravity or OpenCode because neither documents a co-author trailer in its current official documentation or source (OpenCode removed its early `bash.txt` trailer by v1.0.0). Older runners ignore the `coauthor` field.
- Open limits: the server does not yet include the numeric GitHub repository ID in `RunnerJobRepo`, so repository matching falls back to the full repository name until sent; `unpushed_worktrees` on the server is still deduplicated by `issue_key + branch`; git commands that read the working tree (`git add`, `diff-index`, `ls-files`, `check-ignore`) still pass `--work-tree=<path>` rather than a directory descriptor, though git stores symlinks as mode `120000` without dereferencing their targets.
- Clean merges use `git merge-tree --write-tree`; conflicts write markers when possible, persist across restarts, and prepend resolution instructions to the prompt. Unresolved markers block commits and pushes. For conflict files without markers (such as modify/delete, binary, mode, file/directory, or rename conflicts), the runner records what preparation left in the working tree; if such a file is unchanged at the end of a turn, it asks once more by name (bounded per conflict, not by the marker-repair counter, and waiting until the final turn on non-final turns other than a pending target sync, which stays pending until the conflict is committed), accepts an unchanged answer only after a turn following the question finishes without failure, commits, and names any files kept as they were in the commit message, job steps, and summary. Absent paths (such as the old path of a rename/rename conflict) are never named as kept files, and are not asked about separately when the related renamed paths changed or already cover the question.
- Token-bearing git fetch and push run only from an isolated temporary bare repository in `sync/`, never inside the agent's working copy.
- Git credentials pass through a scoped credential helper reading from the single process environment, never in arguments or config files.
- Only the job branch (in public repositories a neutral `kura/<12-char id tail>` with `-2`, `-3`, ... on fresh retries; in private repositories `kura/<lower issue key>`) is pushed, with a lease check and ancestry verification. Existing branches keep their name across updates, repository visibility changes, project key renames, and moves to another project. When the server expects a new branch (`expect_new_branch: true`), the runner refuses to take over an unrelated branch of the same name that already exists on the remote. Runners before 2.3 leave jobs and git actions needing a neutral branch waiting until updated, without falling back to the key. A rejected push reports the remote's `--porcelain` rejection line and `remote:` lines (shortened and without tokens or URL credentials). Because the GitHub App does not ask for the `Workflows` permission, pushes changing files under `.github/workflows` are rejected by GitHub; the job names the files, leaves the decision to a person, and keeps the commit on the runner.
- In public repositories (`repo.private` is `false`, or omitted by a server before 2.3), commit messages, merge messages, pull request titles, bodies, and drafts strip present and former keys of the project (keeping words such as `UTF-8` or `SHA-256`) and fall back to neutral texts (`Update changes`, `Merge branch updates`) instead of the issue key. Private repositories keep the existing texts.
- Repository names, issue keys, branch names, and clone URLs are validated against path traversal, symlinks, and option injection. `objects/info/alternates`, `refs/replace`, and `config.worktree` tampering are rejected.
- `internet` (`off`, `docs`, `read`, `open`) is passed to the program adapter: `off` disables web search, URL fetch, external MCP servers, and shell network; `docs` (first value of new projects) enables documentation MCP servers and web search while blocking URL fetch and shell network; `read` (default when a new project's first connected repository is public) also allows URL fetch while keeping the shell sandbox closed where supported; `open` also opens the shell. With `read`, an agent can send text out through a page address or a search; `docs` closes page fetching (search can still carry untrusted text or leak a query), and `off` closes all web tools. Existing projects keep their stored value.

### What each program can enforce

Based on the official documentation and the code in `internal/runner/program/` for Claude Code `2.1.358`, Codex `0.180.0`, Antigravity `1.6.4`, and OpenCode `v2.6.7`:

| Program | `off` | `docs` | `read` | `open` | Search fetches pages live? | Fetch blocks localhost/private/link-local in `read` |
|---|---|---|---|---|---|---|
| Claude Code (`2.1.358`) | `--disallowedTools` adds `WebSearch,WebFetch`; omits external MCP; neither in `permissions.allow`; Bash sandbox allows only Kura host | `--disallowedTools` adds `WebFetch`; `permissions.allow` adds `WebSearch` and external MCP; Bash sandbox stays closed | `permissions.allow` adds `WebSearch`, `WebFetch`, and external MCP (needed because `--permission-prompts none` denies unlisted tools); Bash sandbox stays closed | Same tool allows as `read`; Bash `allowLocalBinding: true` and `allowedDomains: ["*"]` | **No** (`WebSearch` returns titles/links/snippets from Anthropic's search backend; full pages require `WebFetch`) | **No**: `WebFetch` and MCP clients run outside the Bash sandbox |
| Codex (`0.180.0`) | `web_search: "disabled"`; `networkAccess: false`; omits external MCP | `web_search: "cached"` (pre-indexed snapshot); `networkAccess: false`; external MCP enabled | `web_search: "live"`; `networkAccess: false`; external MCP enabled | `web_search: "live"`; `networkAccess: true`; external MCP enabled | **`cached`**: answers from OpenAI's search cache without fetching arbitrary live pages; **`live`**: fetches live web results and can open pages (`open_page`) | **No**: no documented host filter for `web_search` in `live` mode |
| Antigravity (`agy acp` `1.6.4`) | Permission handler refuses `fetch`/`read_url_content`/`open_browser_url`, `search_web`/`web_search`, and external MCP | Permission handler refuses fetch tools; allows `search_web`/`web_search` and external MCP; `--sandbox` stays on | Allows search, fetch, and external MCP; `--sandbox` stays on | Allows search, fetch, external MCP; `--sandbox` stays on | **Not known** (its docs describe `search_web` returning summarized snippets; separate `read_url_content` fetches URLs) | Yes in ACP permission requests (DNS rebinding and redirects not filtered) |
| OpenCode (`opencode acp` `v2.6.7`) | `OPENCODE_CONFIG_CONTENT` sets `webfetch: deny`, `websearch: deny`, `"websearch": false`; permission handler refuses fetch, search, and external MCP | `OPENCODE_CONFIG_CONTENT` sets `webfetch: deny` (keeps `websearch` on); permission handler refuses fetch and allows search and external MCP | Allows fetch, search, and external MCP | Allows fetch, search, and external MCP | **Yes** for configured live search providers (Exa/Tavily/hosted query live indexes; no documented cached-only mode) | Permission requests block literal localhost/private/link-local URLs; shell and redirects are not filtered. **No inner shell sandbox**: shell `execute` commands bypass `webfetch` rules unless blocked by container/firewall |

- **External MCP transport and failure handling**:
  - **Claude Code**: private `0600` `mcp.json` with `${KURA_MCP_KEY_*}` env vars, `--strict-mcp-config`, `MCP_TIMEOUT=10000`; a failed external server emits a notice without stopping the job. If `kura` itself fails to connect, the job stops as failed (`The Kura tools were not reachable.`) without pushing. The same holds for the other programs.
  - **Codex**: Streamable HTTP with `bearer_token_env_var` excluded from `shell_environment_policy`, `required: false`, `startup_timeout_sec: 10`; user servers stay disabled; retries with Kura only on non-auth/non-model startup failure.
  - **Antigravity (`agy acp`)**: `session/new` `mcpServers` uses HTTP when `mcpCapabilities.http` is true, else `kura mcp` stdio bridge; retries with Kura only on non-auth startup failure.
  - **OpenCode (`opencode acp`)**: `session/new` `mcpServers` uses HTTP when `mcpCapabilities.http` is true, else `kura mcp` stdio bridge; user servers disabled; retries with Kura only on non-auth startup failure. On Linux the outer `bubblewrap` wall hides runner/other-program/secret files and the container isolates commands, **but OpenCode itself cannot sandbox shell network access**.

- All external MCP server keys are added to the job redactor and cleared when the job exits. They never appear in logs, steps, error details, or process arguments.
- Servers that fail URL validation (`https` only, no userinfo, no private/local addresses) are skipped with a status step line before starting the program.
- External MCP servers are passed per job from the runner owner's settings (`/me/mcp-servers`), and keys are sent only to that owner's runner.
- While running a job, the agent's temporary Kura key may read and write in that one project only: no other project, no delete, no settings, and no members. It can create at most `projects.agents_new_issues` issues per job (default 10, range 0..50; including sub-issues and `plan` entries). See [agents.md](agents.md#what-an-agent-may-do-in-kura-during-a-job) for `agents_found` and blocked-job resume behavior.
- Before creating a commit in `commitTurnLocked`, the runner checks added and modified files with `internal/leak`: sensitive file names (`.env` / `.env.*` except `.example`/`.sample`/`.template`, `*.pem`, `*.key`, `id_rsa*`, `*.p12`, `*.kdbx`, known tool credentials files), files larger than 5 MB, and added lines matching private key blocks, known token prefixes (including `kura_`), or signed web tokens. On a hit nothing is committed or pushed; the agent gets one repair turn naming file, line, and kind (never the value), and if still present the job moves to `waiting` (`wait_cause: "leak"`) while keeping the worktree. Managers can allow specific paths or globs in `/projects/{id}/leak-allows`. This guard catches accidental leaks of known shapes, not an agent that splits or encodes a secret, and commit messages, pull request texts, and allowed paths are not checked.
- Fresh retries (`fresh: true`) clear saved sessions and start a numbered branch (`-2`, `-3`, ... on the same kind of branch: neutral in public repositories, key-based in private ones) from the newest default branch while leaving old branches, worktree folders, and pull requests untouched. Switching agent or program on an issue drops all older sessions for that issue and notes the prior agent/program in the first prompt. Renamed project keys and moved issues keep their recorded branch and reuse existing worktree folders.
- When an adapter reports `SessionFull` (context window exceeded), the runner rotates once per job to a fresh session carrying the handover note and brief last message. When a job ends with an open question, the runner requests a brief handover note even under 3 minutes and skips the brain turn.
- `rights: local` commits locally without pushing or opening a pull request. `rights: full` currently behaves like `pull_request` on the runner so no git push token enters an agent process environment. Automated merging on the server (`agents_merge: auto` or `top_agent`) only runs when `agents_rights` is `full`.
- Program-free follow merges (`POST /runner/git-actions/{id}/git`, `POST /runner/git-actions/{id}/result`) run in the runner's bare repository with `merge-tree --write-tree` and a two-parent merge commit pushed with `--force-with-lease` against `expected_head`. They never rebase, never force-push over foreign commits, never touch forks, and defer to turn-boundary sync when a job is active for the same issue on the runner.
- After each committed turn, the runner reports up to 500 non-generated changed file paths against the merge base (`POST /runner/jobs/{id}/paths`, renames as both names, leaving out lock files and `linguist-generated` files from `.gitattributes`), along with commit, changed-file, added-line, and removed-line counts (`git diff --numstat -M -z`). On job end it also reports `unpushed_commits` when local work remains unpushed. When a pull request is merged (or its remote branch is gone) while a job finishes commits, the runner never pushes to the merged branch or rewrites history; if the unpushed commits still change file content against the present default branch (refreshed with a read token even when canceled, stopped, or timed out, compared via `git merge-tree --write-tree --merge-base` on Git 2.40+ with a `diff-tree` fallback on Git 2.38/2.39), it reports the commit count and up to 10 changed files so Kura notifies the agent above (or the person who receives failed jobs, inbox-only) once, including when a stopped job's report arrives before the merge. If a job branch disappears between `ls-remote` and `fetch`, the runner lists the remote once more and fetches only the default branch instead of failing with `remote unreachable`; read-only jobs end as `stopped` without creating a local branch from the default branch or starting the program, and write jobs probe once and end `stopped` when the server reports `branch_merged` (continuing to start when a push token is granted). When a job later ends `failed`/`time` on an already-merged branch, it is recorded as `stopped` without waking the agent above, and if it (or a `stopped` job on an already-merged branch) still holds unread non-pull-request inputs, a follow-up queued job carries them onto the next branch without the old `pr_number`, `branch`, or `head_sha` (unless a person stopped the job or access was lost). Unstarted waiting or unhanded queued pull-request jobs (`ci`, `conflict`, `pr_comment`, `review`, `review_changes` with `attempt` 0) tied to a merged pull request are canceled with `"The pull request was merged"` (clearing an idle `queued`/`waiting` issue state) unless they hold unread non-pull-request inputs, in which case they stay open detached from the merged pull request.
- Stacked branches (`repo.base_branch`) start from the blocker branch. A branch that has an open pull request keeps the base of it: an issue that blocks it only since then does not become its base. A blocker no longer holds queued work once it has at least one pull request (from `agent_pulls` or moving, non-removed `git_change_issues`), none open or draft, and every merged pull request has reached its repository's default branch (closed-only or PR-less blockers still hold; stacked blockers with merged PRs stop counting in stack depth too). Waiting jobs refresh automatically when pull requests open, change state or base, merge, or are linked or unlinked. Jobs created for `review`, `merge`, `review_changes`, `ci`, `conflict`, or `pr_comment` set `ignores_blockers` (and queued jobs carrying an unread input of those kinds also ignore blockers), keeping the exemption across interruptions, limits, moves, and retries while `reason` becomes `resume`, `limit`, or `retry` as usual (only `review` and `merge` keep their reason); they never wait for blockers and never take a blocker branch as their base. Jobs for `agent_message`, `message`, `mentioned`, and `answered` (and queued jobs carrying an unread input of those kinds) also never wait for blockers and keep their `reason` (with `ignores_blockers` remaining `false`) across interruptions, limits, moves, and retries (except `agent_message` retries when the job received an owing input or became blocked while assigned, which become `retry` so owed work waits on the blocker while any unread `agent_message` input still starts at once), while still keeping a ready blocker branch as their stack base and telling the agent in its prompt which issues still block the work so it does not begin it; any job carrying an unread `agent_message` input also keeps the `message_agent` reply instruction in its prompt regardless of `reason`. `answered`, `message`, `mentioned` (when assigned to the agent), an open `agent_message` job that received `assigned`, `answered`, `message`, or `mentioned` for the assignee (even after delivery), and follow-up `agent_message` jobs from work that already owed a resume (carried over as `resume` only while a blocker holds, keeping `agent_message` when unblocked) still queue a waiting `resume` when done. When `agents_lead_watch` is enabled, a team agent is free, and a queued job waits only on a holding blocker for 5 minutes (not backlog, open questions, missing plans, `wait_cause`, or limits), Kura sends one `lead_stuck` notice (`blocker_wait`) per blocker and issue naming the blocker key and what helps (finish it, merge its pull request, or remove the relation) without escalating to Needs you. After the lower pull request merges (including squash or rebase merge), `retarget` merges the default branch with `merge-tree --write-tree --merge-base=<old_base_sha>` so only the upper branch's own changes remain, even when the blocker branch was deleted.
- Branches that Kura created and pushed for an issue (recorded in `agent_jobs.pushed_head_sha` / `agent_job_pushes` / finished `runner_worktree_actions` push actions; a `kura/...` name alone is not enough, a head only fetched into `agent_jobs.head_sha` is ignored, and never the default branch) are deleted at GitHub by `ReadGitRepos` once their pull requests are all merged or closed, or once the issue is finished or in the trash with no pull request, provided no job is queued, waiting, or running on the branch and no open pull request or job uses it as its base. Before deleting, Kura checks that GitHub's head still matches a commit Kura recorded pushing for that issue, repository, and branch across `agent_job_pushes`, `agent_jobs.pushed_head_sha`, and finished `runner_worktree_actions` push actions (never `agent_jobs.head_sha`; if somebody else pushed onto it, the branch is left untouched) and checks that no open pull request exists on GitHub. When deleting an unmerged or PR-less branch loses commits not reachable from the default branch, Kura records one `issue.branch_deleted` event on the issue with the branch name and last commit SHA. Transient failures retry with backoff up to 5 times and then stop with a warning in the log; `404` and `422 "Reference does not exist"` count as done. Reopening an issue whose branch was deleted starts a new numbered branch from the default branch (`-2`, `-3`, ...).
- Every worktree (normal and review) receives the default branch as a local ref (`refs/heads/<default>`), refreshed at each preparation without running git inside the working copy's `.git`, so `git diff <default>...HEAD` works offline without keeping a remote. A branch with no own commits starts on the newest default branch commit. Open pull requests that are only behind the default branch are not updated automatically (to avoid extra CI runs).
- A conflict when pushing the final turn after a person pushed to the same branch starts up to two conflict resolution turns in the same session instead of failing the job immediately. Commits pushed by anyone other than the runner block automatic merging. The runner keeps commits it created for an issue, repository, and branch in `worktrees.json` until `POST /runner/jobs/{id}/pull-request` accepts them, so a commit created in an earlier job whose push was refused is still reported and recorded in `agent_job_pushes` when a later job pushes it (without counting it in the later job's `commits_count`, which job summaries prefer when present). When checking a pull request before merging, commits recorded in `agent_job_pushes` for another non-fork pull request of the same repository are accepted once that other pull request is merged into the default branch (for example after a squash merge of the branch below); while it is open, draft, or merged only into another branch, the merge is refused naming it without locking out that head (recorded once per head and reason via `issue.merge_refused`, and waking the top agent once more after the other pull request lands in the default branch), and if it was closed without merging or the commit is not in `agent_job_pushes`, the merge is refused for that head as before. When an open pull request moves to a head commit that Kura did not push and no author job, sent git action, or sent worktree push action is open for it, Kura checks the history with `hasNewWorkSinceChanges` against the latest agent push head and recent heads recorded on finished worktree push actions (`runner_worktree_actions.head_sha`): heads matching a finished worktree push action continue checks and review as new work without entering `agent_job_pushes` or allowing automatic merge, a clean merge of the base branch on top of either continues checks and review (keeping existing approval rules against that exact base, without adding the commit to `agent_job_pushes` or allowing automatic merge), a head reported as actually pushed at the end of an author job via `EndRequest.pushed_head_sha` without a pull request report (`agent_jobs.pushed_head_sha`, persisted in job state across restarts; older runners that omit it leave the column empty; `LastPushedOID` / `EndRequest.head_sha` also only record commits pushed by the runner, never fetched or fast-forwarded remote heads) stays quiet without recording `issue.pull_outside_commit`, and any other commit or unreadable history is recorded once on the issue as `issue.pull_outside_commit` with the short commit SHA and next step (without sending mail). When `agents_lead_watch` is enabled and the author has an eligible direct lead, refused automated merges, commits from outside on a pull request, and automated reviews that cannot start also record one `lead_stuck` notice per cause and head (never on a refused `merge_pull_request` call made by the lead itself, and notifying managers immediately when the lead is itself the reviewer that cannot start or when the issue is already assigned to a person or another agent, escalating an unwoken event if reassigned while the cause is still open, keeping a woken event open after reassignment to another agent until 2 hours pass or the cause clears (for a review that cannot start, it stays open even after the reviewer is enabled, resumed, or replaced until a review job is queued or running, a verdict is given for that head, the head moves, or the issue leaves review, and the message tells the lead to move the issue out of review and back after fixing the setup), and never holding unrelated reasons from **Needs you**; agents still cannot merge commits from outside, and nobody reviews their own work), escalating to managers after 2 hours, on pass-on, or when the lead is ineligible. When automatic merging skips a behind pull request because the head is not in `agent_job_pushes`, it records `issue.merge_refused` once instead of stalling silently.
- Jobs ending `done` without any commit and without a pull request report `"Done without changes to code"` in `detail`.
- Jobs with reason `review` or `project.read_only: true` (team nodes whose effective duty is `divides`) run read-only in a separate `work/<issue-key>-review` clone with `rights: local`, no merge of the default branch, and no push token or pull request rights on the server. Any edits made by the agent are discarded with `ResetWorktree` after each turn and at job end, and cleanup deletes only the disposable directory without touching the author's branch ref. When a review job reviews a linked, open or draft, non-fork pull request of the same repository, the server sends `review_head_sha`, `review_pr_number`, and (when not the default branch) `review_branch` (holding jobs for a branch Kura did not create until a runner is 2.5.10 or newer). The runner fetches that commit (from the pull request branch, `refs/pull/<number>/head`, or the commit SHA directly) into `refs/kura-review/<worktree-key>` (removed with the review copy), checks it out as detached `HEAD` without granting push rights or treating the branch as owned by Kura, and fails the job without starting the program or falling back to an existing copy if that commit cannot be fetched. Pull requests from forks stay excluded as before.
- Offline step spools are bounded (4 MiB / 2,000 steps per job). Permanent 4xx refusals (except 401, 403, 408, 409, and 429) are not retried unchanged.
- Tool call steps record compact JSON input (redacted and capped to the step body limit) across Claude Code, Codex, Antigravity, and OpenCode, and failed tool results are recorded as `error` steps.
- Pull request titles and bodies come from explicit `PR-Title:` and `PR-Body:` ... `End-PR` blocks written by the agent (never from the last message to the team). Without `PR-Body:`, Kura falls back to the issue title and cleaned, shortened description (stripping HTML, links, images, and `@mentions` for outside issues). Kura writes no issue key into titles, texts and commits, because it finds the work by its branch and the readers of a repository cannot open the issue; the agent uses one only where the repository does. When a `Commit:` or `PR-Title:` line exceeds 72 characters, the runner asks the agent once for a shorter line instead of cutting it mid-sentence. While an issue has an open question, new pull requests are deferred (or kept as a draft stating that an answer is pending) and are not marked ready for review. Links and paths pointing at `file://` or runner folders are rewritten to repository-relative paths in pull requests, commits, and agent comments/handovers/questions. When the agent provides an updated explicit pull request text on an open pull request that Kura opened, Kura updates only title/body fields whose GitHub text still matches the hash Kura last wrote, so human edits are never overwritten. Trailer, email, and agent-maker link rules continue to apply while keeping Markdown indentation and blank lines.
- Streaming text chunks are joined and secrets are scrubbed across chunk boundaries using a trailing holdback window.

### How job tokens are counted

Each runner job counts only the tokens spent by its own process attempts, never earlier turns restored when resuming a session (so three jobs in one chat add up to what the session used, and a retry after `limit` counts each attempt once):

- **Claude Code (`2.1.358`)**: official Agent SDK docs (and a separate signed-in check across three resumed processes without subagents; live subagent runs were not tested here) state that since v2.1.277, `result.modelUsage` includes earlier totals restored by `--resume`, while `result.usage` covers only the current turn's main loop (with final `output_tokens`, excluding subagents and internal calls). Nothing is saved between processes: on the first result of a resumed process, `modelUsage` only sets the in-memory baseline and turn 1 counts `result.usage` plus streamed subagent `assistant` messages (`helper: true`). Later turns in the same process (and all turns in a fresh process) count `modelUsage` deltas against that in-memory baseline. Because Claude Code omits foreground subagent text/thinking blocks by default and `assistant` messages carry `message_start` `output_tokens` placeholders, the output of helpers can be a little low in that first turn of a resumed process. Subagent usage stays under `helper: true` both live and after a result, so mid-turn snapshots never double-count against a `helper: false` row on the server.
- **Codex (`0.180.0`)**: official app-server source/docs (live signed-in runs were not tested) state that `thread/tokenUsage/updated` carries lifetime thread totals in `tokenUsage.total` (preserved across `thread/resume`) and the latest API response in `tokenUsage.last`, without a per-model split or helper flag. Totals and baselines are tracked per `threadId` so alternating parent and child (subagent) notifications never look like compaction resets, and non-main `turn/started` notifications do not touch `ownTurns` or `activeTurnID`. Because forked or resumed child threads can carry non-zero starting totals (from parent rollout history or prior jobs), the first update of the resumed main thread (once a turn started by this process emits usage; replayed baselines before `turn/start` are ignored) and of every child thread counts `tokenUsage.last`, falling back to `tokenUsage.total` only when `last` is missing. Compaction resets apply per thread and deltas are attributed to the active model.
- **OpenCode (`v2.6.7`)**: official ACP docs confirm `session/prompt` `result.usage` sums only that prompt's model calls in the current session (not earlier resumed turns) and excludes child sessions. `session/load` replays and `usage_update` notifications are ignored.
- **Antigravity (`1.6.4`)**: reads only standard ACP per-turn `result.usage` from `session/prompt` responses (suppressing `session/load` replays and ignoring unverified `_meta.antigravity.turnUsage`). Live resumed `agy acp` behavior could not be verified while signed out.

## Isolated build worker (`kura build-worker`)

When `projects.agents_build` is enabled, builds and tests never run inside the runner container or beside sign-in files. Instead, `runner/compose.yaml` pairs each `runner-<person>` service with a separate `builder-<person>` container (`runner/builder.Dockerfile`):

- **Isolation**: `builder-<person>` has no `/data` volume, no `runner.json`, no Kura token, and no sign-in files. It mounts only its own build/cache volume (`/work`) and a small socket volume (`/run/kura-build`) shared with its runner, on its own bridge network with `enable_icc: "false"`, `cap_drop: [ALL]`, `no-new-privileges:true`, `read_only: true`, `init: true`, PID/CPU/memory limits, and UID/GID `65532:65532`. It gets no user namespaces, no unmasked `/proc`, and no added capabilities.
- **Per-project homes and Landlock**: each project gets its own directory at `/work/projects/<project-id>/` holding `HOME`, all caches (`.cache`, `CARGO_HOME`, `RUSTUP_HOME`, Go, npm, pnpm, Bun, Gradle, Maven, pip, uv), `mise` tool installs and shims, build copies (`builds/<work-key>/`), and per-run temp directories (`tmp/run-*`). Both `build_setup` and build commands run through the hidden helper `kura build-exec`, which locks its thread, sets `no_new_privs`, applies Linux Landlock rules (ABI 1–6: `REFER` from 2, `TRUNCATE` from 3, `IOCTL_DEV` from 5, signal and abstract Unix socket scopes from 6), and executes `/bin/sh`. Commands may read and execute system directories (`/usr`, `/bin`, `/sbin`, `/lib*`, `/etc`, `/opt`), read `/proc` and `/sys`, write only to standard device nodes (`/dev/null`, `/dev/zero`, `/dev/full`, `/dev/random`, `/dev/urandom`, `/dev/tty`, `/dev/ptmx`, `/dev/pts`), and read and write their own project directory, its temp directory, `/dev/shm` (when present, without execute), and `/tmp` (unless `/work` is under `/tmp`). Other projects, `/work` itself, `/work/.kura-meta`, `/work/tmp`, and `/run/kura-build` are denied. If the kernel lacks Landlock, builds are refused with an error unless `KURA_BUILD_UNCONFINED=true` is set on the worker (`KURA_BUILD_UNCONFINED=true` runs builds without Landlock filesystem isolation, so one project can read and modify another project's copies, caches, and tools). Legacy `/work/builds` and `/work/.cache` directories from older versions are no longer used.
- **Worker socket and process cleanup**: the worker checks `SO_PEERCRED` on incoming socket connections and refuses any peer whose visible PID descends from the worker (the runner runs in another container, so its PID appears as `0`). On Linux the worker becomes a child subreaper (`PR_SET_CHILD_SUBREAPER`) and tags each run with a random `KURA_BUILD_RUN_ID`. While runs are active, a `SIGCHLD` reaper reaps exited reparented children (zombies) that the worker did not start itself, leaving living processes and worker-started children (`cmd.Wait`) untouched so long builds do not fill the PID limit. When a run ends, times out, or is canceled, the worker kills its process group and then kills and reaps every descendant of the worker that does not belong to a still-running build or tracked `git` helper, so detached daemons (`setsid`, Gradle, `sccache`) do not outlive their run.
- **Network allowlist proxy (`kura build-proxy`)**: in `runner/compose.yaml`, `builder-<person>` joins only an `internal: true` bridge network (`<person>-build-net`) with no direct route or external DNS egress. A separate `proxy-<person>` container runs `kura build-proxy` from the same image (no `/data` or `/work` volume, read-only root, `cap_drop: [ALL]`, `mem_limit: 128m`), bridging `<person>-build-net` to `<person>-build-egress-net`. Its control socket (`/run/kura-proxy/proxy.sock`, mode `0600`) is shared only with `runner-<person>`, never mounted in `builder-<person>`.
  - For each build, the runner registers random per-build credentials (`user` + `pass`) and the project's `build_net_list` / `build_net_hosts` over the control socket, then passes `HTTP_PROXY`, `HTTPS_PROXY`, `ALL_PROXY` (both cases) and `NO_PROXY=localhost,127.0.0.1,::1` into the build environment after dummy `build_env` values so `build_env` cannot override them.
  - Credentials are checked in constant time and deleted when the build ends (or its TTL expires), tearing down active tunnels. Project identity is never derived from source IP.
  - Only ports `80` and `443` are allowed. The proxy resolves names itself, refuses loopback, private, link-local, unspecified, multicast, CGNAT, and IPv4-mapped IPv6 addresses (including mixed public+private DNS answers), dials the validated IP directly without re-resolving, and never follows redirects.
  - Built-in hosts live in `internal/buildproxy/hosts.go` (covering npm, pnpm, yarn, Node.js, Go, Python/PyPI/uv, Rust/crates.io/rustup, mise, and GitHub releases/archives). Project managers in a browser session can switch `build_net_list` off (on for new projects, off for existing ones) and add up to 100 custom host names (no scheme, optional `:443` or `:80`, leading `*.` requires at least two domain labels).
  - Refused hosts return `403` and are appended to the build output as one line (`build-proxy: refused <host> (a project manager can add host names in the settings of the project; ...)`).
  - Tools that ignore proxy variables (`curl --noproxy '*'`, raw sockets, direct DNS) fail inside the `internal: true` network. On macOS runners without a container, this list does not apply (builds do not run there today).
  - Hosts on the built-in list that allow public uploads (such as GitHub, npm, PyPI, crates.io, and `storage.googleapis.com`) remain reachable; the list raises the bar against exfiltration rather than eliminating it.
- **Remaining limits**: within one project, issues share the project's caches, tools, and Landlock domain. `/tmp` and `/dev/shm` are shared across projects (`/tmp` is mounted `noexec` in `runner/compose.yaml`, and `/dev/shm` has no Landlock execute right), and `/proc` is readable without `hidepid`, so concurrent builds in the same container can read each other's `/proc/<pid>/environ` (which holds only dummy `build_env` values, ephemeral per-build proxy credentials valid only for that build's allowlist, and `KURA_BUILD_RUN_ID`, no Kura or git tokens). Because `KURA_BUILD_RUN_ID` is visible in `/proc`, a malicious concurrent build could tag a detached child with another running build's token; that child is still killed when the other build ends.
- **Image (`runner/builder.Dockerfile`)**: Debian 13.7-slim with `build-essential`, `pkg-config`, `git`, `python3`, `curl`, `file` (`1:5.46-5`), `ripgrep` (`14.1.1-1+b4`), `xz-utils`, `ca-certificates`, `mise` (`v2026.12.6`, released 2026-12-09, SHA-256 verified), `chromium-headless-shell` (`156.0.8078.159-1~deb13u1`, trixie-security update), `fonts-liberation` (`1:2.1.5-3`), and `kura`. Go and Node are not baked in; `build_setup` fetches needed toolchains into each project's home via `mise`. Measured unpacked image sizes (`linux/arm64`, before adding `file` and `ripgrep`): `kura-runner` ~347 MB, `kura-builder` ~1.02 GB before Chromium (`mise` binary 169 MB) and ~1.79 GB with Chromium (+773 MB / 737 MiB). Published Debian trixie installed package sizes for the added packages (not measured as a rebuilt image): `file` 79 kB (`amd64`) / 119 kB (`arm64`), `libmagic1t64` 244 kB (`amd64`) / 260 kB (`arm64`), `libmagic-mgc` 10,154 kB (shared magic database), and `ripgrep` 4,810 kB (`arm64`) / ~5,278 KiB (`amd64`). Set `KURA_BUILDER_IMAGE` in `.env` to use a custom image that provides `/usr/local/bin/kura` (omitting Chromium cleanly disables browser tools).
- **Finding project `mise` tools**: `run_build` and `start_app` put `.local/share/mise/shims` first on `PATH` and set `MISE_IDIOMATIC_VERSION_FILE_ENABLE_TOOLS` (`bun,deno,dotnet,elixir,erlang,go,java,node,npm,pnpm,python,ruby,rust,swift,yarn,zig`), `MISE_NOT_FOUND_AUTO_INSTALL=0`, and `MISE_NOT_FOUND_SYSTEM_FALLBACK=0`. Shims read `mise.toml`, `.tool-versions`, `go.mod`, `go.work`, `.go-version`, `package.json` (`devEngines.runtime`, `devEngines.packageManager`, and `packageManager`; `engines.node` is ignored by `mise`), and the other idiomatic version files of those tools. Only the pin of the current folder and the folders above it counts; for a tool pinned only in a subfolder that you want available at the root (for example `pnpm` pinned in `web/package.json`), run `mise use -g pnpm@<version>` in `build_setup`. A missing pinned version is not installed automatically and stops with `Tool not installed for shim` instead of falling back to a system binary such as `/usr/bin/python3`. When `mise` has installed a tool (so its shim exists) but no version is set in the current folder or above it, the shim stops with `No version is set for shim` and hints at `mise use -g`; if `mise` has installed no version of the tool, there is no shim and the system program runs. If `build_setup` previously used `mise use -g go@<new>` while `go.mod` pins an older uninstalled version, run `mise install` in `build_setup` (or pass `mise x go@<new> -- ...`). An untrusted repository config runs nothing and causes shims to fail until `build_setup` trusts it.
- **Headless browser and apps (`internal/browser`, `internal/buildworker/browser.go`)**: when `projects.agents_build` and `projects.agents_browser` are enabled, the builder image provides `/usr/bin/chromium-headless-shell`, and `KURA_BROWSERS > 0` on the runner (default `2`, `0` disables, capped at `8`), non-review jobs receive `start_app`, `stop_app`, `browser_open`, `browser_act`, `browser_look`, `browser_read`, and `browser_show` on the `runner` local MCP server.
  - **Chromium sandbox**: tested under the exact `runner/compose.yaml` builder walls (`cap_drop: [ALL]`, `no-new-privileges:true`, `read_only: true`, no seccomp change, no `systempaths=unconfined`), Chromium exits with `No usable sandbox!` (exit 1). Rather than widening container rights, the builder launches `chromium-headless-shell` with `--no-sandbox --disable-setuid-sandbox` inside `kura build-exec` (Linux Landlock), because the page under test and the build are the same trust (both execute code from this job). Set `KURA_BROWSER_SANDBOX=true` on the worker only if running inside a kernel/profile where Chromium's sandbox works.
  - **Pipe only, no open port**: CDP speaks NUL-terminated JSON over `--remote-debugging-pipe` (fds 3/4) from pure Go (`internal/browser`), with no Node and no open debug port.
  - **Proxy auth and URL limits**: `browser_open` allows only `http://localhost:<app port>` and `http://127.0.0.1:<app port>`. `file:`, `data:`, `chrome:`, other loopback ports, and downloads (`Browser.setDownloadBehavior: deny`) are refused. External subresources route through `kura build-proxy`; per-session proxy credentials are never placed in Chromium's argv or environment and are answered only via CDP `Fetch.authRequired` when challenge `source` is `Proxy` and origin matches `build_proxy_addr`.
  - **App slots vs build places**: running apps (`start_app`, one per job, 30-minute idle timeout, logs readable via `build_output`) use their own semaphore (`MaxConcurrentApps = 8`) instead of consuming `build_places` (`m.places`, default `1`), so two jobs running apps cannot deadlock or block everybody's builds. The builder has one loopback for all jobs of its owner, so an app is refused when its port is taken (after 10 seconds, in case it was just stopped), and code of one job can reach the app of another. Active apps and browsers protect their build copy and temp directories from cleanup and orphan reaping.
  - **Browser slots and profiles**: at most `KURA_BROWSERS` browsers run concurrently on a runner (additional callers wait in a queue like builds). Each browser gets a fresh profile directory under `/work/projects/<project-id>/tmp/browser-*`, closes after 5 minutes idle or when the job/app ends, and deletes its profile directory.
  - **Measured memory (`linux/arm64`, 1 browser, 1 page open under Landlock)**: 9 processes, `sum_VmRSS` 484.2 MB, `sum_PSS` 213.2 MB, container `cgroup` `memory.current` 104.1 MB (screenshot 10,523 bytes).
  - **MCP image support across the four programs**: `browser_look` returns MCP `ImageContent` plus `TextContent` without `structuredContent` (preventing Codex from dropping the image block when `structuredContent` is present). Claude Code (`2.1.358`) and Codex (`0.180.0`) accept MCP `ImageContent` blocks (Claude CLI shows metadata only, not inline preview); OpenCode (`v2.6.7`) converts PNG/JPEG MCP images to attachments for vision models (text-only models reject them); Antigravity (`agy 1.6.4`) follows ACP `ContentBlock` image support when the model allows images, though official public docs for `agy acp` MCP tool-result image forwarding specifically could not be verified.
- **Temp directory**: Docker `--tmpfs /tmp` defaults to `noexec`, which blocks compiled test binaries (`fork/exec ... permission denied`). Each build run sets `TMPDIR` and `GOTMPDIR` to a fresh directory under `/work/projects/<project-id>/tmp/` so `/tmp` stays `noexec`. When `/tmp` is mounted `noexec` and a command fails trying to execute a program from `/tmp`, the build or app output ends with a hint naming that `$TMPDIR` folder (and the build copy) as executable locations.
- **Worker and proxy settings**: `kura build-worker` reads `KURA_BUILD_DIR` (default `/work`), `KURA_BUILD_SOCKET` (default `/run/kura-build/build.sock`), and `KURA_BUILD_UNCONFINED` (default unset/`false`). `kura build-proxy` reads `KURA_BUILD_PROXY_LISTEN` (default `:3128`) and `KURA_BUILD_PROXY_CONTROL` (default `/run/kura-proxy/proxy.sock`). On the runner side, `build_socket` / `KURA_BUILD_SOCKET`, `build_proxy_socket` / `KURA_BUILD_PROXY_SOCKET`, and `build_proxy_addr` / `KURA_BUILD_PROXY_ADDR` configure the socket paths and proxy address.
- **No fallback**: if no worker is connected (for example a runner without Docker), nothing is built on the runner host; the project reports `build_no_worker: true` and the prompt tells the agent to push and let CI check.
- **Syncing**: the runner never shares its worktree with the worker. Before a build, it snapshots non-ignored files (without `.git`) from its bare repository using a persistent per-worktree index, streams blobs through one `git cat-file --batch` process, and sends deltas to `/work/projects/<project-id>/builds/<issue-key>` (protocol version 2 carries `project_id` on every copy message). On a full sync the worker removes non-ignored files that were not sent. After the build, changed non-ignored files (lock files, generated code, snapshots) come back with path, `.git`, symlink-escape, `.gitignore`, count (2,000 files), and size (20 MiB/file, 100 MiB total) checks; if the agent changed, created, or deleted a file while the build ran, the agent's copy is kept and named in `kept_files`. The build copy state reflects only what was really sent and received and is dropped on error, cancel, or sync failure. `node_modules`, `target`, and caches stay under `/work/projects/<project-id>/` and count toward total reported disk usage across all projects (cached in the background, not walked during health checks). Cleaning enforces limits across all projects together: expired copies first, then leftover temp directories, then finished and idle copies (oldest last use first), then caches of idle projects (oldest-used project first; never below the limit unless `cleanAll` or low free space, and never while a build, kept app, or open browser of that project is running—only running and starting builds hold back new builds, while caches of a project busy only for a kept app or browser are cleaned once they end), and finally `mise` tools unused for 30 days. While a build is held back by disk cleanup or removal of an old copy, the worker sends an optional `status` message with `wait_reason` (`cleaning_disk` or `removing_copy`; older runners ignore it and older builders omit it) so `build_wait`, `build_queue`, and `build_output` report why. Build copies are removed when their issue worktree is cleaned up, and orphaned copies left while the worker was unavailable are reconciled on reconnect.
- **Queue and deadline rule**: `build_places` is 1..8 (default 1), `build_minutes` is 1..60 (default 10), and at most 20 builds may wait. Within a project, waiting builds follow `order_builds`; across projects, slots are assigned strictly by age (including when the server is unreachable). Builds for the same issue work key never run concurrently on the same copy. While a job waits for a place or builds, its deadline pauses by `min(wait, build_minutes) + min(run, timeout_minutes)`, capped at `3 * build_minutes` total extension per job. Stopping a job, ending a job, or shutting down the runner cancels its waiting/active builds and kills their process groups. Program MCP tool timeouts are set per server for Claude Code (`timeout: 7200000` ms) and Codex (`tool_timeout_sec: 7200`); OpenCode (`KURA_BUILD_WAIT_SEC=20`) and Antigravity (`KURA_BUILD_WAIT_SEC=120`) return `still_running: true` before their MCP timeout so the agent uses `build_wait` instead of restarting the build.
- **Dummy env**: `project_env` values (at most 100 entries, 4 KB each, 64 KB total) go only to the build worker; secret-like values and reserved names are rejected. `build_setup` runs on a fresh build copy and whenever `build_setup` or a lock file changes, and is never read from a file in the repository.
- **Nested `bubblewrap` note**: see [Container profiles](#container-profiles-runnerseccomp-bwrapjson-runnerapparmor-kura-runner) above. `runner/compose.yaml` sets `systempaths=unconfined` and `runner/seccomp-bwrap.json` for the runner container only.
