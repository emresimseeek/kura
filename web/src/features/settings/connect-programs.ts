import type { ApiKey } from "@/api/types";
import { t } from "@/i18n";
import { persisted } from "@/lib/persisted";
import type { KeyOwner } from "./components/key-parts";

export type ConnectProgramId = "claude code" | "codex" | "antigravity" | "opencode" | "other";

export interface ConnectProgram {
  id: ConnectProgramId;
  queryValue: string;
  label: () => string;
}

export const connectPrograms = [
  { id: "claude code", queryValue: "claude-code", label: () => "Claude Code" },
  { id: "codex", queryValue: "codex", label: () => "Codex" },
  { id: "antigravity", queryValue: "antigravity", label: () => "Antigravity" },
  { id: "opencode", queryValue: "opencode", label: () => "OpenCode" },
  { id: "other", queryValue: "other", label: () => t("settings.connect.programOther") },
] as const satisfies readonly ConnectProgram[];

export const lastConnectProgram = persisted<ConnectProgramId>("connect.program", "claude code");

export function findConnectProgram(id: ConnectProgramId): ConnectProgram {
  return connectPrograms.find((item) => item.id === id) ?? connectPrograms[0];
}

/** Maps a ?program= query value to a supported program tab. */
export function parseConnectProgram(raw: string | undefined): ConnectProgramId | undefined {
  if (!raw) return undefined;
  const normalized = raw.trim().toLowerCase().replaceAll(/[-_]+/g, " ");
  switch (normalized) {
    case "claude":
    case "claude code":
      return "claude code";
    case "codex":
      return "codex";
    case "antigravity":
      return "antigravity";
    case "opencode":
    case "open code":
      return "opencode";
    case "other":
      return "other";
    default:
      return undefined;
  }
}

export type ProgramInstructions =
  | { kind: "command"; command: string }
  | { kind: "config"; filePath: string; config: string }
  | { kind: "config_and_command"; filePath: string; config: string; command: string }
  | { kind: "url"; url: string };

/** Builds the CLI commands or config snippets for connecting a program without an API key. */
export function getProgramInstructions(
  program: ConnectProgramId,
  serverOrigin: string,
  windows: boolean,
): ProgramInstructions {
  const origin = serverOrigin.replace(/\/+$/, "");
  const mcpUrl = `${origin}/mcp`;

  switch (program) {
    case "claude code":
      return {
        kind: "command",
        command: `claude mcp add --transport http --scope user kura ${mcpUrl}\nclaude mcp login kura`,
      };
    case "codex":
      return {
        kind: "command",
        command: `codex mcp add kura --url ${mcpUrl}`,
      };
    case "antigravity":
      return {
        kind: "config",
        filePath: windows
          ? "%USERPROFILE%\\.gemini\\config\\mcp_config.json"
          : "~/.gemini/config/mcp_config.json",
        config: JSON.stringify(
          {
            mcpServers: {
              kura: {
                serverUrl: mcpUrl,
              },
            },
          },
          null,
          2,
        ),
      };
    case "opencode":
      return {
        kind: "config_and_command",
        filePath: windows
          ? "%USERPROFILE%\\.config\\opencode\\opencode.json"
          : "~/.config/opencode/opencode.json",
        config: JSON.stringify(
          {
            $schema: "https://opencode.ai/config.json",
            mcp: {
              servers: {
                kura: {
                  type: "remote",
                  url: mcpUrl,
                  codemode: false,
                },
              },
            },
          },
          null,
          2,
        ),
        command: "opencode mcp auth kura",
      };
    case "other":
      return {
        kind: "url",
        url: mcpUrl,
      };
  }
}

export type ConnectState = "waiting" | "allowed" | "connected";

/** True when a non-revoked connection belongs to the selected program tab. */
export function matchesProgramConnection(
  key: ApiKey,
  program: ConnectProgramId,
  ownersById: ReadonlyMap<string, Pick<KeyOwner, "name" | "program">>,
): boolean {
  if (key.revoked_at !== null) return false;
  if (key.kind === "key") return false;
  if (program === "other") {
    return key.kind === "browser" || key.last_used_via === "mcp";
  }

  const owner = ownersById.get(key.user_id);
  const ownerProgram = owner?.program?.trim().toLowerCase() ?? "";
  if (ownerProgram) return ownerProgram === program;

  const client = key.last_used_client.toLowerCase();
  const normalizedClient = client.replaceAll(/[-_]+/g, " ");
  const compactProgram = program.replaceAll(" ", "");
  if (
    normalizedClient.includes(program) ||
    normalizedClient.replaceAll(" ", "").includes(compactProgram)
  ) {
    return true;
  }

  const ownerName = owner?.name.trim().toLowerCase() ?? "";
  return ownerName === program;
}

/**
 * Derives the live state shown in step 3 from connections that are newer than the newest one
 * at the time when the page opened. Those from before never trigger "allowed" or "connected".
 */
export function resolveConnectState(
  keys: readonly ApiKey[] | undefined,
  program: ConnectProgramId,
  newestBefore: number | undefined,
  ownersById: ReadonlyMap<string, Pick<KeyOwner, "name" | "program">>,
): ConnectState {
  if (!keys || newestBefore === undefined) return "waiting";
  let sawAllowed = false;
  for (const key of keys) {
    if (key.created_at <= newestBefore) continue;
    if (!matchesProgramConnection(key, program, ownersById)) continue;
    if (key.last_used_via === "mcp") return "connected";
    sawAllowed = true;
  }
  return sawAllowed ? "allowed" : "waiting";
}

export type HookInstructions =
  | {
      kind: "command";
      command: string;
      noteKey:
        | "settings.connect.hookWaiterNote"
        | "settings.connect.hookCodexNote"
        | "settings.connect.hookOpencodeNote";
      windowsNoteKey?: "settings.connect.hookWindowsBashNote";
    }
  | { kind: "none" };

/** Returns all active browser connections belonging to the selected program tab. */
export function findProgramConnections(
  keys: readonly ApiKey[] | undefined,
  program: ConnectProgramId,
  ownersById: ReadonlyMap<string, Pick<KeyOwner, "name" | "program">>,
): ApiKey[] {
  if (!keys) return [];
  return keys.filter((key) => matchesProgramConnection(key, program, ownersById));
}

function shellQuote(value: string): string {
  return `'${value.replaceAll("'", "'\\''")}'`;
}

/**
 * Builds the single terminal command that installs the optional wake hook for a
 * program. The wake key is read silently from the terminal into a mode 0600
 * file so it never appears on a command line or in shell history.
 */
export function getProgramHookInstructions(
  program: ConnectProgramId,
  serverOrigin: string,
  windows: boolean,
): HookInstructions {
  const origin = serverOrigin.replace(/\/+$/, "");
  const pollUrl = `${origin}/api/v1/wake/poll`;
  const keySetupFor = (folder: string) =>
    [
      `umask 077 && mkdir -p ~/.config/kura/${folder} && chmod 700 ~/.config/kura ~/.config/kura/${folder}`,
      `printf '%s\\n' ${shellQuote(pollUrl)} > ~/.config/kura/${folder}/wake-url`,
      `printf 'Wake key: ' && ( if [ -t 0 ]; then stty -echo; trap 'stty echo' EXIT; fi; IFS= read -r k; printf '\\n'; test -n "$k" && printf '%s\\n' "$k" > ~/.config/kura/${folder}/wake-key && chmod 600 ~/.config/kura/${folder}/wake-key )`,
    ].join(" && \\\n");

  switch (program) {
    case "claude code": {
      const cmd = [
        keySetupFor("claude-code"),
        `curl -fsSL ${shellQuote(`${origin}/hooks/wake.sh`)} -o ~/.config/kura/wake.sh && chmod 700 ~/.config/kura/wake.sh`,
        [
          "python3 - <<'PY'",
          "import json, os",
          'p = os.path.expanduser("~/.claude/settings.json")',
          "os.makedirs(os.path.dirname(p), exist_ok=True)",
          "d = json.load(open(p)) if os.path.exists(p) else {}",
          'h = d.setdefault("hooks", {})',
          'wdir = os.path.expanduser("~/.config/kura/claude-code")',
          'script = os.path.expanduser("~/.config/kura/wake.sh")',
          'cmd = f\'KURA_WAKE_DIR="{wdir}" "{script}" wait\'',
          'entry = {"hooks": [{"type": "command", "command": cmd, "asyncRewake": True, "timeout": 3600}]}',
          'for ev in ("SessionStart", "Stop"):',
          '    cur = [g for g in h.get(ev, []) if not any("wake.sh" in str(x.get("command", "")) for x in g.get("hooks", []))]',
          "    cur.append(entry)",
          "    h[ev] = cur",
          'with open(p, "w") as f: json.dump(d, f, indent=2); f.write("\\n")',
          "PY",
        ].join("\n"),
      ].join(" && \\\n");
      return {
        kind: "command",
        command: cmd,
        noteKey: "settings.connect.hookWaiterNote",
        windowsNoteKey: windows ? "settings.connect.hookWindowsBashNote" : undefined,
      };
    }
    case "codex": {
      const cmd = [
        keySetupFor("codex"),
        `curl -fsSL ${shellQuote(`${origin}/hooks/wake.sh`)} -o ~/.config/kura/wake.sh && chmod 700 ~/.config/kura/wake.sh`,
        [
          "python3 - <<'PY'",
          "import json, os",
          'home = os.environ.get("CODEX_HOME") or os.path.expanduser("~/.codex")',
          'p = os.path.join(home, "hooks.json")',
          "os.makedirs(home, exist_ok=True)",
          "d = json.load(open(p)) if os.path.exists(p) else {}",
          'h = d.setdefault("hooks", {})',
          'wdir = os.path.expanduser("~/.config/kura/codex")',
          'script = os.path.expanduser("~/.config/kura/wake.sh")',
          'cmd = f\'KURA_WAKE_DIR="{wdir}" "{script}" check\'',
          'entry = {"hooks": [{"type": "command", "command": cmd, "timeout": 10}]}',
          'for ev in ("Stop", "UserPromptSubmit"):',
          '    cur = [g for g in h.get(ev, []) if not any("wake.sh" in str(x.get("command", "")) for x in g.get("hooks", []))]',
          "    cur.append(entry)",
          "    h[ev] = cur",
          'with open(p, "w") as f: json.dump(d, f, indent=2); f.write("\\n")',
          "PY",
        ].join("\n"),
      ].join(" && \\\n");
      return {
        kind: "command",
        command: cmd,
        noteKey: "settings.connect.hookCodexNote",
        windowsNoteKey: windows ? "settings.connect.hookWindowsBashNote" : undefined,
      };
    }
    case "opencode": {
      const cmd = [
        keySetupFor("opencode"),
        "mkdir -p ~/.config/opencode/plugins",
        `curl -fsSL ${shellQuote(`${origin}/hooks/wake-plugin.mjs`)} -o ~/.config/opencode/plugins/wake-plugin.mjs`,
      ].join(" && \\\n");
      return {
        kind: "command",
        command: cmd,
        noteKey: "settings.connect.hookOpencodeNote",
        windowsNoteKey: windows ? "settings.connect.hookWindowsBashNote" : undefined,
      };
    }
    case "antigravity":
    case "other":
      return { kind: "none" };
  }
}
