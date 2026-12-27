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

/** CLI command that removes an existing MCP entry before adding a browser sign-in. */
export function getProgramRemoveCommand(program: ConnectProgramId): string | null {
  switch (program) {
    case "claude code":
      return "claude mcp remove kura -s user";
    case "codex":
      return "codex mcp remove kura";
    case "antigravity":
    case "opencode":
    case "other":
      return null;
  }
}

export type ConnectState = "waiting" | "allowed" | "connected";

const knownClientPrograms: Readonly<Record<string, string>> = {
  antigravity: "antigravity",
  "antigravity-client": "antigravity",
  "claude code": "claude code",
  "claude-code": "claude code",
  cline: "cline",
  "code - oss": "vs code",
  codex: "codex",
  "codex-mcp-client": "codex",
  cursor: "cursor",
  "cursor-vscode": "cursor",
  "gemini cli": "gemini cli",
  "gemini-cli-mcp-client": "gemini cli",
  opencode: "opencode",
  "roo code": "roo code",
  "visual studio code": "vs code",
  "vs code": "vs code",
  zed: "zed",
};

function isClientVersion(word: string): boolean {
  return !word.includes(" ") && /\d/.test(word);
}

function clientKnownProgram(lastUsedClient: string): string | null {
  let text = lastUsedClient.trim().toLowerCase();
  if (!text) return null;
  const direct = knownClientPrograms[text];
  if (direct) return direct;
  const space = text.lastIndexOf(" ");
  if (space > 0 && isClientVersion(text.slice(space + 1))) {
    text = text.slice(0, space).trim();
  }
  return knownClientPrograms[text] ?? null;
}

// Mirrors httpLibraries in internal/service/programs.go.
const httpLibraryClients = new Set([
  "aiohttp",
  "apache-httpclient",
  "axios",
  "bun",
  "curl",
  "deno",
  "go-http-client",
  "got",
  "java-http-client",
  "mozilla",
  "node",
  "node-fetch",
  "okhttp",
  "python",
  "python-httpx",
  "python-requests",
  "reqwest",
  "ruby",
  "undici",
]);

function isHttpLibraryClient(lastUsedClient: string): boolean {
  const lower = lastUsedClient.trim().toLowerCase().replaceAll("/", " ");
  const space = lower.indexOf(" ");
  const library = space >= 0 ? lower.slice(0, space) : lower;
  return httpLibraryClients.has(library);
}

/**
 * Resolves the canonical program ID of a connection, preferring a known program in
 * last_used_client and falling back to the agent's program when last_used_client is empty,
 * or when a browser sign-in last recorded an HTTP library (such as curl after a file transfer).
 * Other non-empty unknown clients and HTTP-library API keys return null.
 */
export function resolveConnectionProgram(
  key: ApiKey,
  ownersById: ReadonlyMap<string, Pick<KeyOwner, "name" | "program">>,
): string | null {
  const client = key.last_used_client.trim();
  if (client !== "") {
    const known = clientKnownProgram(client);
    if (known) return known;
    if (key.kind !== "browser" || !isHttpLibraryClient(client)) {
      return null;
    }
  }
  const owner = ownersById.get(key.user_id);
  const ownerProgram = owner?.program?.trim().toLowerCase() ?? "";
  if (ownerProgram) return ownerProgram;
  const ownerName = owner?.name.trim().toLowerCase() ?? "";
  return ownerName || null;
}

function matchesProgramOwner(
  key: ApiKey,
  program: ConnectProgramId,
  ownersById: ReadonlyMap<string, Pick<KeyOwner, "name" | "program">>,
): boolean {
  return resolveConnectionProgram(key, ownersById) === program;
}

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

  return matchesProgramOwner(key, program, ownersById);
}

function usesApiKey(
  key: ApiKey,
  program: ConnectProgramId,
  ownersById: ReadonlyMap<string, Pick<KeyOwner, "name" | "program">>,
  now: number,
): boolean {
  if (key.kind !== "key" || key.revoked_at !== null || key.last_used_via !== "mcp") return false;
  if (key.expires_at !== null && key.expires_at <= now) return false;
  return matchesProgramOwner(key, program, ownersById);
}

/**
 * True when the selected program has an active API key used over MCP and no active browser
 * connection.
 */
export function hasApiKeyOnlyConnection(
  keys: readonly ApiKey[] | undefined,
  program: ConnectProgramId,
  ownersById: ReadonlyMap<string, Pick<KeyOwner, "name" | "program">>,
  now = Date.now(),
): boolean {
  if (!keys || program === "other") return false;
  if (keys.some((key) => matchesProgramConnection(key, program, ownersById))) return false;
  return keys.some((key) => usesApiKey(key, program, ownersById, now));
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

/** Returns what can have a wake key: sign-ins in the browser first, then API keys used over MCP. */
export function findWakeConnections(
  keys: readonly ApiKey[] | undefined,
  program: ConnectProgramId,
  ownersById: ReadonlyMap<string, Pick<KeyOwner, "name" | "program">>,
  now = Date.now(),
): ApiKey[] {
  if (!keys) return [];
  return [
    ...keys.filter((key) => matchesProgramConnection(key, program, ownersById)),
    ...keys.filter((key) => usesApiKey(key, program, ownersById, now)),
  ];
}

function isConnectionActive(key: ApiKey, now: number): boolean {
  if (key.revoked_at !== null) return false;
  return key.expires_at === null || key.expires_at > now;
}

function isOlderConnection(candidate: ApiKey, target: ApiKey): boolean {
  if (candidate.created_at !== target.created_at) {
    return candidate.created_at < target.created_at;
  }
  return candidate.id < target.id;
}

function replacedPredecessors(target: ApiKey, allKeys: readonly ApiKey[], now: number): ApiKey[] {
  if (target.kind !== "browser" || !isConnectionActive(target, now)) return [];
  const found: ApiKey[] = [];
  const visited = new Set<string>([target.id]);
  const queue: number[] = [target.created_at];
  while (queue.length > 0) {
    const stepAt = queue.shift() as number;
    for (const candidate of allKeys) {
      if (visited.has(candidate.id)) continue;
      if (candidate.user_id !== target.user_id) continue;
      if (candidate.kind !== "browser" || candidate.name !== target.name) continue;
      if (candidate.revoked_at === null) continue;
      if (candidate.expires_at !== null && candidate.expires_at <= now) continue;
      if (candidate.revoked_at !== stepAt || candidate.created_at > stepAt) continue;
      visited.add(candidate.id);
      queue.push(candidate.created_at);
      found.push(candidate);
    }
  }
  return found;
}

/**
 * Returns revoked browser connections replaced by active sign-ins of the same agent, computer
 * name, and program (following replacement chains, never crossing purposeful disconnects).
 */
export function findReplacedBrowserConnections(
  activeConnections: readonly ApiKey[],
  allKeys: readonly ApiKey[] | undefined,
  ownersById: ReadonlyMap<string, Pick<KeyOwner, "name" | "program">>,
  now = Date.now(),
): ApiKey[] {
  if (!allKeys || activeConnections.length === 0) return [];
  const found = new Map<string, ApiKey>();
  for (const target of activeConnections) {
    const targetProg = resolveConnectionProgram(target, ownersById);
    if (!targetProg) continue;
    for (const candidate of replacedPredecessors(target, allKeys, now)) {
      if (resolveConnectionProgram(candidate, ownersById) === targetProg) {
        found.set(candidate.id, candidate);
      }
    }
  }
  return [...found.values()];
}

/**
 * Returns the newest older active connection (or revoked browser sign-in replaced by active)
 * of the same agent and program that has a wake key when active is confirmed to have none,
 * or null otherwise.
 */
export function findOlderWakeConnection(
  active: ApiKey | null,
  connections: readonly ApiKey[],
  hasWakeKeyById: ReadonlyMap<string, boolean>,
  ownersById: ReadonlyMap<string, Pick<KeyOwner, "name" | "program">>,
  now = Date.now(),
): ApiKey | null {
  if (!active || !isConnectionActive(active, now)) return null;
  if (hasWakeKeyById.get(active.id) !== false) return null;
  const activeProg = resolveConnectionProgram(active, ownersById);
  if (!activeProg) return null;
  const replacedIds = new Set(
    replacedPredecessors(active, connections, now).map((item) => item.id),
  );
  let best: ApiKey | null = null;
  for (const item of connections) {
    if (item.id === active.id || item.user_id !== active.user_id) continue;
    const isReplaced = item.revoked_at !== null && replacedIds.has(item.id);
    if (!isReplaced && (!isConnectionActive(item, now) || !isOlderConnection(item, active))) {
      continue;
    }
    if (resolveConnectionProgram(item, ownersById) !== activeProg) continue;
    if (hasWakeKeyById.get(item.id) !== true) continue;
    if (!best || isOlderConnection(best, item)) best = item;
  }
  return best;
}

/**
 * Returns the newest active connection of the same agent and program that is newer than active
 * and confirmed to have no wake key when active already has one, or null otherwise.
 */
export function findNewerMissingWakeConnection(
  active: ApiKey | null,
  connections: readonly ApiKey[],
  hasWakeKeyById: ReadonlyMap<string, boolean>,
  ownersById: ReadonlyMap<string, Pick<KeyOwner, "name" | "program">>,
  now = Date.now(),
): ApiKey | null {
  if (!active || !isConnectionActive(active, now)) return null;
  if (hasWakeKeyById.get(active.id) !== true) return null;
  const activeProg = resolveConnectionProgram(active, ownersById);
  if (!activeProg) return null;
  let best: ApiKey | null = null;
  for (const item of connections) {
    if (item.id === active.id || item.user_id !== active.user_id) continue;
    if (!isConnectionActive(item, now)) continue;
    if (!isOlderConnection(active, item)) continue;
    if (resolveConnectionProgram(item, ownersById) !== activeProg) continue;
    if (hasWakeKeyById.get(item.id) !== false) continue;
    if (!best || isOlderConnection(best, item)) best = item;
  }
  return best;
}

export interface LostWakeMatch {
  connection: ApiKey;
  older: ApiKey;
}

/**
 * Returns every listed active connection without a wake key that has an older (or replaced)
 * connection of the same agent and program with one, newest connection first.
 */
export function findLostWakeConnections(
  activeConnections: readonly ApiKey[],
  allKeys: readonly ApiKey[],
  hasWakeKeyById: ReadonlyMap<string, boolean>,
  ownersById: ReadonlyMap<string, Pick<KeyOwner, "name" | "program">>,
  now = Date.now(),
): LostWakeMatch[] {
  const matches: LostWakeMatch[] = [];
  for (const connection of activeConnections) {
    const older = findOlderWakeConnection(connection, allKeys, hasWakeKeyById, ownersById, now);
    if (older) matches.push({ connection, older });
  }
  matches.sort((a, b) => (isOlderConnection(a.connection, b.connection) ? 1 : -1));
  return matches;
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
  const setupCmd = (folder: string, target: string, mode: "wait" | "check" | "plugin") =>
    `sh -c "$(curl -fsSL ${shellQuote(`${origin}/hooks/setup.sh`)})" setup ${shellQuote(origin)} ${folder} ${target} ${mode}`;

  switch (program) {
    case "claude code":
      return {
        kind: "command",
        command: setupCmd("claude-code", "~/.claude/settings.json", "wait"),
        noteKey: "settings.connect.hookWaiterNote",
        windowsNoteKey: windows ? "settings.connect.hookWindowsBashNote" : undefined,
      };
    case "codex":
      return {
        kind: "command",
        command: setupCmd(
          "codex",
          // biome-ignore lint/suspicious/noTemplateCurlyInString: shell variable expansion
          '"${CODEX_HOME:-$HOME/.codex}/hooks.json"',
          "check",
        ),
        noteKey: "settings.connect.hookCodexNote",
        windowsNoteKey: windows ? "settings.connect.hookWindowsBashNote" : undefined,
      };
    case "opencode":
      return {
        kind: "command",
        command: setupCmd("opencode", "~/.config/opencode/plugins", "plugin"),
        noteKey: "settings.connect.hookOpencodeNote",
        windowsNoteKey: windows ? "settings.connect.hookWindowsBashNote" : undefined,
      };
    case "antigravity":
    case "other":
      return { kind: "none" };
  }
}
