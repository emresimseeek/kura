# Runner

`kura runner` runs your Kura agents on a machine you control. It connects outward to the Kura server over HTTPS (long polling) and runs only the agents that belong to the person who paired it.

Program adapters are registered separately from the runner loop; if `kura runner status` prints `none built into this version`, the binary has no program adapters compiled in yet.

## Platforms

- Linux and macOS are supported.
- On Windows the `kura` binary builds, and `kura runner` reports that it is not supported yet.

## Pairing and running

1. Create a one-time pairing code in Kura (valid for 10 minutes, usable once).
2. Pair the machine:

   ```sh
   kura runner pair https://kura.example.com CODE
   ```

   Pass `--name NAME` before the address to choose a custom runner name (defaults to the hostname). HTTP is accepted only for `localhost`, `127.0.0.1`, and `::1`.
3. Check status:

   ```sh
   kura runner status
   ```

4. Start the runner:

   ```sh
   kura runner
   ```

A second `kura runner` started with the same token replaces the first one. The replaced process stops its running programs and exits.

On `SIGTERM` or `SIGINT`, the runner stops its active programs, flushes buffered steps best effort, and reports its remaining state to the server so a restarted runner can resume interrupted jobs.

## Sign-in of programs

Sign in to each coding agent program directly with its own command on the runner machine (or inside its container). Kura and `kura runner` never read, copy, or send a program's sign-in files.

`kura runner status` checks installed programs and sign-in state without spending model tokens.

## Folders

The runner uses `KURA_RUNNER_DIR` when set, otherwise `<user config directory>/kura/runner`:

- `runner.json` (mode `0600`): server address, runner token, name, and local limits (`disk_limit_gb`, `worktree_days`).
- `repos/<name>.git`: bare clones owned by the runner; the agent's working copy never links to them.
- `work/<issue-key>`: standalone git clone of the job branch with no remote configured, so the agent can read `git status`, `git diff`, and `git log` while the runner never trusts its `.git` directory.
- `jobs/<id>` (mode `0700`): per-job private directory removed when the job finishes.
- `state/`: non-secret job state, worktree cleanup index, and bounded offline step spool files (mode `0600`). No runner tokens, API keys, or git tokens are stored here.
- `sync/`: temporary isolated bare repositories used for token-bearing git fetch and push, removed immediately after each operation.

## Limits

Set optional limits in `runner.json`:

- `disk_limit_gb` (default `20`, measured in GiB): when the runner folder reaches this size, clean worktrees of finished issues are removed oldest first.
- `worktree_days` (default `3`): clean worktrees of finished issues older than this are removed at startup and after jobs end.

Worktrees with uncommitted changes, switched branches, tampered metadata, or unpushed commits are never deleted automatically; the runner keeps them and logs a warning.

Other limits:

- Concurrency (`max_jobs`) and per-job time limits (`minutes`) come from the server.
- Offline step spools are bounded (4 MiB / 2,000 steps per job). When full, the oldest text steps are dropped and replaced by a single marker step; job completion data is kept separately and never evicted by steps.
- New jobs are paused (`free: 0`) when free disk space drops below 256 MiB.

## Security and limits of protection

What the runner protects against:

- Outward HTTPS only (no inbound port); redirects are refused on API and git requests so tokens never follow redirects to another host.
- Each git command runs with minimal environment, system and global config disabled, `core.hooksPath` disabled, `fsmonitor` disabled, attributes and filter programs disabled, submodule recursion disabled, `fsckObjects` enabled, and `GIT_CONFIG_COUNT` overriding repository-local config.
- Agents do not commit. After each turn, the runner stages all non-ignored files from `work/<issue-key>` using its own bare repository and temporary index (`--git-dir`, `--work-tree`, `GIT_INDEX_FILE`), ignoring `work/<issue-key>/.git`. Any changes—including files committed locally by the agent—become one commit on top of the job branch with the setup's `git_name` and `git_email`. The message comes from the last line starting with `Commit: ` (otherwise `<KEY> <title>`), with trailer lines (`Co-authored-by:`, `Signed-off-by:`, `Generated with`) stripped. No changes means no commit.
- Token-bearing git fetch and push never execute inside the agent's working copy or shared bare clone; the runner fetches only `refs/heads/<branch>` into a fresh isolated bare repository in `sync/` with no token, then talks to the remote only from that isolated repository.
- Git credentials are passed through a scoped credential helper (`credential.useHttpPath=true`) reading from the single git process environment—never in command arguments or config files—and tokens are scrubbed from logs, steps, errors, and pull request bodies.
- Only the job branch (`kura/<lower issue key>`) is pushed, with a lease check and ancestry verification so a branch moved or created by someone else is never overwritten.
- Repository names, issue keys, branch names, and clone URLs are validated against path traversal, symlinks, and option injection. Repository `objects/info/alternates`, `refs/replace`, and `config.worktree` tampering are rejected.
- Project setting `network: false` is passed to the program adapter so the agent's shell is restricted to Kura at most.
- Project rights `local` still commit locally after turns, but never push or open a pull request. `rights: full` currently behaves the same as `pull_request` on the runner so no git push token is ever placed in an agent process environment.

What the runner cannot protect against:

- An unsandboxed agent running as the same OS user can read or modify files outside its worktree, including `runner.json` and other repositories. Run one container or OS user per person, with CPU and memory limits and no access to other users' volumes.
- After a hard `SIGKILL` of `kura runner` (unlike `SIGTERM`/`SIGINT`), the runner cannot terminate already-spawned adapter child processes whose PIDs are not exposed by the `program.Session` interface. Running the runner in a dedicated container/PID namespace ensures orphaned processes are reaped when the container stops.
