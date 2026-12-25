# Runner

`kura runner` runs your Kura agents on a machine you control. It connects outward to the Kura server over HTTPS (long polling) and runs only the agents that belong to the person who paired it.

Built-in program adapters cover `claude code`, `codex`, `antigravity`, and `opencode`.

## Requirements and platforms

- Linux and macOS are supported.
- On Windows the `kura` binary builds, and `kura runner` reports that it is not supported yet.
- `git` 2.38 or newer is required (checked at startup for `git merge-tree --write-tree`).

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

At most one job per issue runs at a time. When a job ends (after `/end`), an input acknowledgement succeeds, or a program's install/sign-in status changes, the runner wakes the waiting poll at most about once per second so queued work starts promptly. After an answer that brings nothing new, the runner waits one second before polling again.

On `SIGTERM` or `SIGINT`, the runner stops its active programs, commits any uncommitted changes locally without pushing, flushes buffered steps best effort, and sends a final poll so a restarted runner can resume interrupted jobs.

## Sign-in of programs

Sign in to each coding agent program directly with its own command on the runner machine (or inside its container). Kura and `kura runner` never read, copy, or send a program's sign-in files.

`kura runner status` checks installed programs and sign-in state without spending model tokens. While running, the runner checks again after any `signed_out` job end, every 10 minutes (with jitter) while any program is missing or signed out, and every 6 hours otherwise.

## Folders

The runner uses `KURA_RUNNER_DIR` when set, otherwise `<user config directory>/kura/runner`:

- `runner.json` (mode `0600`): server address, runner token, name, and local limits (`disk_limit_gb`, `worktree_days`).
- `repos/<name>.git`: bare clones owned by the runner; the agent's working copy never links to them.
- `work/<issue-key>`: standalone git clone of the job branch with no remote configured, so the agent can read `git status`, `git diff`, and `git log` while the runner never trusts its `.git` directory.
- `jobs/<id>` (mode `0700`): per-job private directory removed when the job finishes.
- `state/`: non-secret job state (including pending merge conflict info and held/delivered input IDs), worktree cleanup index, and bounded offline step spool files (mode `0600`). No runner tokens, API keys, or git tokens are stored here.
- `sync/`: temporary isolated bare repositories and index files used for commits, merges, and token-bearing git fetch/push, removed immediately after each operation.

## Limits and lifecycle

Set optional limits in `runner.json`:

- `disk_limit_gb` (default `20`, measured in GiB): when the runner folder reaches this size, clean worktrees of finished issues are removed oldest first.
- `worktree_days` (default `3`): clean worktrees of finished issues older than this are removed at startup and after jobs end.

Worktrees with uncommitted changes, tampered metadata, or unpushed commits are never deleted automatically; the runner keeps them and logs a warning. Worktrees currently in use by a job are skipped during cleanup.

Other limits and behavior:

- Concurrency (`max_jobs`) and per-job time limits (`minutes`) come from the server.
- After a turn completes with no waiting or queued inputs (or after a failed turn), the runner asks the program to finish cleanly instead of waiting until the time limit.
- Inputs are acknowledged only once the program reads them (immediately for `now=true`, when a later turn starts, at ACP turn completion, or at exit when absent from `Undelivered`). Inputs held by the runner before the program reads them are reported in `holds` on each poll so the server does not keep resending them.
- Streaming text chunks (`Part=true`) are joined before creating steps and flushed when the message ends, at another event, at 4,000 bytes, or after 2 seconds. Secrets are scrubbed across chunk boundaries using a trailing holdback window, and texts longer than 4,096 bytes are split into multiple steps instead of truncated.
- When a program compacts its own context, the adapter reports a `Context compacted` status notice. Kura never triggers or alters compaction settings.
- Offline step spools are bounded (4 MiB / 2,000 steps per job). When full, the oldest text steps are dropped and replaced by a single marker step; job completion data is kept separately and never evicted by steps.
- Permanent 4xx refusals (except 401, 403, 408, 409, and 429) are not retried unchanged: step batches are halved down to one step and dropped with a marker if still refused; a refused `/end` is retried once in minimal form (no usage or `until`) and then dropped with an error log.
- New jobs are paused (`free: 0`) when free disk space drops below 256 MiB.

## Security and limits of protection

What the runner protects against:

- Outward HTTPS only (no inbound port); redirects are refused on API and git requests so tokens never follow redirects to another host.
- Each git command runs with minimal environment, system and global config disabled, `core.hooksPath` disabled, `fsmonitor` disabled, attributes and filter programs disabled, submodule recursion disabled, `fsckObjects` enabled, and `GIT_CONFIG_COUNT` overriding repository-local config.
- Agents do not commit. After each turn (and locally on stop or timeout, without pushing), the runner stages all non-ignored files from `work/<issue-key>` using its own bare repository and temporary index (`--git-dir`, `--work-tree`, `GIT_INDEX_FILE`), ignoring `work/<issue-key>/.git`. Any changes—including files committed locally by the agent—become one commit on top of the job branch with the setup's `git_name` and `git_email`. The message comes from the last line starting with `Commit: ` (otherwise `<KEY> <title>`), with trailer lines (`Co-authored-by:`, `Signed-off-by:`, `Generated with`, `Made-by:`, `Assisted-by:`, `Reviewed-by:`), email addresses, and agent-maker links rejected or stripped. No changes means no commit.
- When reusing a working copy whose remote branch moved, or when `repo.merge_default` is set, the runner integrates the target commit before starting the program using `git merge-tree --write-tree` (preserving ignored files and blocking writes through symlinked parent directories). Clean merges get a two-parent commit; conflicts write markers into the working copy, persist the conflict list across restarts, and prepend resolution instructions to the prompt. Unresolved conflict markers block commits/pushes and fail the job naming the files.
- At job end, if pushing fails because the remote branch moved, the runner integrates the remote branch once and retries pushing once; during a job, a refused push is deferred without stopping the run.
- Token-bearing git fetch and push never execute inside the agent's working copy or shared bare clone; the runner fetches only `refs/heads/<branch>` into a fresh isolated bare repository in `sync/` with no token, then talks to the remote only from that isolated repository.
- Git credentials are passed through a scoped credential helper (`credential.useHttpPath=true`) reading from the single git process environment—never in command arguments or config files—and tokens are scrubbed from logs, steps, errors, and pull request bodies.
- Only the job branch (`kura/<lower issue key>`) is pushed, with a lease check and ancestry verification so a branch moved or created by someone else is never overwritten.
- Repository names, issue keys, branch names, and clone URLs are validated against path traversal, symlinks, and option injection. Repository `objects/info/alternates`, `refs/replace`, and `config.worktree` tampering are rejected.
- Project setting `network: false` is passed to the program adapter so the agent's shell is restricted to Kura at most.
- Project rights `local` still commit locally after turns, but never push or open a pull request. `rights: full` currently behaves the same as `pull_request` on the runner so no git push token is ever placed in an agent process environment.

What the runner cannot protect against:

- An unsandboxed agent running as the same OS user can read or modify files outside its worktree, including `runner.json` and other repositories. Run one container or OS user per person, with CPU and memory limits and no access to other users' volumes.
- After a hard `SIGKILL` of `kura runner` (unlike `SIGTERM`/`SIGINT`), the runner cannot terminate already-spawned adapter child processes whose PIDs are not exposed by the `program.Session` interface. Running the runner in a dedicated container/PID namespace ensures orphaned processes are reaped when the container stops.
