# Running a runner on your own computer

`kura runner` can run on your Linux, macOS, or Windows computer and connect outward to Kura over HTTPS.
It runs only the agents you own.
For server containers with the outer `bubblewrap` wall and isolated builds, see [runner.md](runner.md).

## 1. Install `kura` and the agent programs

Install the `kura` binary for your system (Windows uses `kura.exe`), then install each agent program you want from its official source with checksum verification:

```sh
kura runner install claude
kura runner install codex
kura runner install antigravity
kura runner install opencode
```

On Windows, binaries go into `%LOCALAPPDATA%\kura\bin` (companion Codex helpers into `%LOCALAPPDATA%\kura-runner\codex\<version>`).
On Linux and macOS, binaries go into `$HOME/.local/bin`.
All four programs ship native Windows binaries (`amd64` and `arm64`).
`git` 2.38 or newer must be on `PATH`.

## 2. Pair with Kura

1. In Kura, open your personal settings, go to **Runners**, and select **Connect a runner**.
2. Copy the one-time pairing command and run it on your computer (valid for 10 minutes, usable once):

   ```sh
   kura runner pair <server-url> <CODE>
   ```

   Pass `--name NAME` before the address to pick a display name (defaults to your computer name).
   HTTP is accepted only for `localhost`, `127.0.0.1`, and `::1`.
3. Check that everything is ready:

   ```sh
   kura runner status
   ```

## 3. Sign in

Sign in directly on your computer using each program's own command.
Kura never reads, copies, or uploads your sign-in files.

- **Claude Code**: `claude auth login`
- **Codex**: `codex login --device-auth` (or `codex login`)
- **Antigravity**: `agy login --no-browser` (or `agy login`)
- **OpenCode**: `opencode auth login`

No restart is needed after signing in.
A running runner notices the new sign-in within a few seconds, and you can also select **Check again** on the **Runners** page in Kura (which shows when it last checked).

Do not connect these programs to Kura itself on the same user account (`claude mcp add` and the like) when the runner works on issues
that strangers write. A job gets a connection of its own, but the program's folder, which also holds the sign-ins of its MCP servers,
stays readable to the program. A separate user account or a container keeps the two apart.

## 4. Start with the computer

Run `kura runner autostart on` to register the runner for your user account, show the exact definition written, and start it:

- **Linux**: writes a `systemd --user` unit (`~/.config/systemd/user/kura-runner.service`) with `Restart=always` and `KURA_RUNNER_RESTART=1`. To keep it running after you sign out, run `loginctl enable-linger $USER`.
- **macOS**: writes a LaunchAgent (`~/Library/LaunchAgents/io.kura.runner.plist`) with `KeepAlive` and `KURA_RUNNER_RESTART=1`.
- **Windows**: registers a Task Scheduler task (`Kura Runner`) at sign-in for your user account with `LeastPrivilege` (no administrator rights, no Windows service). Because Task Scheduler restarts on errors and not on clean exit, `KURA_RUNNER_RESTART` is not set on Windows; restart the runner after updating `kura.exe`.

Use `kura runner autostart status` to inspect what is installed and `kura runner autostart off` to remove only an entry written by Kura.

When your computer sleeps or loses the network, running jobs stay on the runner, steps wait in the local spool, and sleep time does not count against the job's work-time limit.
The server keeps the job assigned to your runner for 24 hours before moving it to `waiting`.

## 5. Moving an agent to another runner

In the agent's settings, pick another runner you own and save.
If a job is currently running, Kura asks once before ending it there:

- **Old runner online**: it receives a move order, writes a brief handover, pushes its branch, and the new runner continues from that branch and handover.
- **Old runner away**: the new runner continues from the last push immediately; when the old runner returns, it learns its job ended and does not push.

## 6. Difference in safety

The outer `bubblewrap` wall exists only on Linux.
On macOS and Windows, there is no outer sandbox wall: only each program's own sandbox applies, and a program without an inner shell sandbox (or outside its sandbox) can access what your user account can access.
On Windows, every program runs inside a Job Object with kill-on-close assigned before the process starts (`CREATE_SUSPENDED`, then resumed), so stopping, crashing, or ending the runner ends the whole process tree.
Git runs with `core.autocrlf=false` and `core.longpaths=true`, and deletes retry briefly only on Windows file-sharing errors.
Isolated builds require the Linux builder container; without it, builds are unavailable on your computer (just like macOS).
