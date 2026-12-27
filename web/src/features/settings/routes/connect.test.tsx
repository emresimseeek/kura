import { act, screen, waitFor, within } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { afterEach, describe, expect, it, vi } from "vitest";
import type { ApiKey } from "@/api/types";
import { instance, makeAccount, makeUser, makeWorkspace } from "@/test/fixtures";
import { mockApi } from "@/test/mock-api";
import { renderApp } from "@/test/render";
import {
  findLostWakeConnections,
  findNewerMissingWakeConnection,
  findOlderWakeConnection,
  findReplacedBrowserConnections,
  findWakeConnections,
  getProgramHookInstructions,
  getProgramInstructions,
  getProgramRemoveCommand,
  hasApiKeyOnlyConnection,
  lastConnectProgram,
  parseConnectProgram,
  resolveConnectState,
} from "../connect-programs";

function makeKey(values: Partial<ApiKey> = {}): ApiKey {
  return {
    id: "key-1",
    user_id: "agent-claude",
    name: "Mac",
    prefix: "kura_abc",
    kind: "browser",
    scopes: ["read", "write"],
    limited: false,
    project_ids: [],
    own_names: false,
    last_used_at: null,
    last_used_ip: "",
    last_used_via: null,
    last_used_client: "",
    last_action: "",
    last_kura_version: "",
    expires_at: null,
    revoked_at: null,
    created_at: Date.now(),
    last_call: null,
    ...values,
  };
}

const baseRoutes = {
  "GET /instance": instance,
  "GET /me": makeAccount({ name: "Nora" }),
  "GET /me/notifications": { unread: 0, items: [] },
  "GET /workspaces": [makeWorkspace({ id: "w1", slug: "acme", name: "Acme" })],
  "GET /workspaces/w1/projects": [],
  "GET /workspaces/w1/members": [
    {
      user: makeUser({ id: "user-1", name: "Nora" }),
      role: "owner",
      limited: false,
      project_ids: [],
      joined_at: 1,
    },
    {
      user: makeUser({
        id: "agent-claude",
        kind: "agent",
        agent_type: "program",
        owner_id: "user-1",
        owner_name: "Nora",
        program: "claude code",
        name: "Claude Code",
      }),
      role: "member",
      limited: false,
      project_ids: [],
      joined_at: 1,
    },
    {
      user: makeUser({
        id: "agent-codex",
        kind: "agent",
        agent_type: "program",
        owner_id: "user-1",
        owner_name: "Nora",
        program: "codex",
        name: "Codex",
      }),
      role: "member",
      limited: false,
      project_ids: [],
      joined_at: 1,
    },
  ],
};

afterEach(() => {
  vi.useRealTimers();
  lastConnectProgram.remove();
  Object.defineProperty(document, "visibilityState", {
    value: "visible",
    configurable: true,
  });
});

describe("connect-programs helpers", () => {
  it("builds exact commands and paths per program for unix and windows without keys", () => {
    const claude = getProgramInstructions("claude code", "https://kura.example.com/", false);
    expect(claude).toEqual({
      kind: "command",
      command:
        "claude mcp add --transport http --scope user kura https://kura.example.com/mcp\nclaude mcp login kura",
    });

    const codex = getProgramInstructions("codex", "https://kura.example.com", true);
    expect(codex).toEqual({
      kind: "command",
      command: "codex mcp add kura --url https://kura.example.com/mcp",
    });

    const opencodeUnix = getProgramInstructions("opencode", "https://kura.example.com", false);
    expect(opencodeUnix.kind).toBe("config_and_command");
    if (opencodeUnix.kind === "config_and_command") {
      expect(opencodeUnix.filePath).toBe("~/.config/opencode/opencode.json");
      expect(JSON.parse(opencodeUnix.config)).toEqual({
        $schema: "https://opencode.ai/config.json",
        mcp: {
          servers: {
            kura: {
              type: "remote",
              url: "https://kura.example.com/mcp",
              codemode: false,
            },
          },
        },
      });
      expect(opencodeUnix.command).toBe("opencode mcp auth kura");
    }

    const opencodeWin = getProgramInstructions("opencode", "https://kura.example.com", true);
    expect(opencodeWin.kind === "config_and_command" && opencodeWin.filePath).toBe(
      "%USERPROFILE%\\.config\\opencode\\opencode.json",
    );

    const antigravityUnix = getProgramInstructions(
      "antigravity",
      "https://kura.example.com",
      false,
    );
    expect(antigravityUnix.kind).toBe("config");
    if (antigravityUnix.kind === "config") {
      expect(antigravityUnix.filePath).toBe("~/.gemini/config/mcp_config.json");
      expect(JSON.parse(antigravityUnix.config)).toEqual({
        mcpServers: {
          kura: {
            serverUrl: "https://kura.example.com/mcp",
          },
        },
      });
    }

    const antigravityWin = getProgramInstructions("antigravity", "https://kura.example.com", true);
    expect(antigravityWin.kind === "config" && antigravityWin.filePath).toBe(
      "%USERPROFILE%\\.gemini\\config\\mcp_config.json",
    );

    const other = getProgramInstructions("other", "https://kura.example.com", false);
    expect(other).toEqual({ kind: "url", url: "https://kura.example.com/mcp" });

    const claudeHook = getProgramHookInstructions(
      "claude code",
      "https://kura.example.com/",
      false,
    );
    expect(claudeHook.kind).toBe("command");
    if (claudeHook.kind === "command") {
      expect(claudeHook.command).toBe(
        `sh -c "$(curl -fsSL 'https://kura.example.com/hooks/setup.sh')" setup 'https://kura.example.com' claude-code ~/.claude/settings.json wait`,
      );
      expect(claudeHook.command).not.toContain("\n");
      expect(claudeHook.command).not.toContain("kura_wk_");
      expect(claudeHook.windowsNoteKey).toBeUndefined();
    }

    const codexHook = getProgramHookInstructions("codex", "https://kura.example.com", true);
    expect(codexHook.kind).toBe("command");
    if (codexHook.kind === "command") {
      expect(codexHook.command).toBe(
        `sh -c "$(curl -fsSL 'https://kura.example.com/hooks/setup.sh')" setup 'https://kura.example.com' codex "\${CODEX_HOME:-$HOME/.codex}/hooks.json" check`,
      );
      expect(codexHook.command).not.toContain("\n");
      expect(codexHook.windowsNoteKey).toBe("settings.connect.hookWindowsBashNote");
    }

    const ocHook = getProgramHookInstructions("opencode", "https://kura.example.com", false);
    expect(ocHook.kind).toBe("command");
    if (ocHook.kind === "command") {
      expect(ocHook.command).toBe(
        `sh -c "$(curl -fsSL 'https://kura.example.com/hooks/setup.sh')" setup 'https://kura.example.com' opencode ~/.config/opencode/plugins plugin`,
      );
      expect(ocHook.command).not.toContain("\n");
    }

    expect(getProgramHookInstructions("antigravity", "https://kura.example.com", false)).toEqual({
      kind: "none",
    });
    expect(getProgramHookInstructions("other", "https://kura.example.com", false)).toEqual({
      kind: "none",
    });
  });

  it("parses query parameter values and resolves connection states", () => {
    expect(parseConnectProgram("codex")).toBe("codex");
    expect(parseConnectProgram("claude-code")).toBe("claude code");
    expect(parseConnectProgram("unknown")).toBeUndefined();

    const openedAt = 1_000;
    const owners = new Map([
      ["agent-claude", { name: "Claude Code", program: "claude code" }],
      ["agent-codex", { name: "Codex", program: "codex" }],
    ]);

    expect(
      resolveConnectState(
        [
          makeKey({ created_at: 999, last_used_via: "mcp" }),
          makeKey({ created_at: 1_500, kind: "key", last_used_via: "mcp" }),
          makeKey({ created_at: 1_500, user_id: "agent-codex", last_used_via: "mcp" }),
          makeKey({ created_at: 1_500, revoked_at: 2_000, last_used_via: "mcp" }),
        ],
        "claude code",
        openedAt,
        owners,
      ),
    ).toBe("waiting");

    expect(
      resolveConnectState(
        [makeKey({ created_at: 1_500, last_used_via: null })],
        "claude code",
        openedAt,
        owners,
      ),
    ).toBe("allowed");

    expect(
      resolveConnectState(
        [makeKey({ created_at: 1_500, last_used_via: "mcp", last_used_at: 1_600 })],
        "claude code",
        openedAt,
        owners,
      ),
    ).toBe("connected");
  });

  it("detects API-key-only MCP connections and returns remove commands", () => {
    expect(getProgramRemoveCommand("claude code")).toBe("claude mcp remove kura -s user");
    expect(getProgramRemoveCommand("codex")).toBe("codex mcp remove kura");
    expect(getProgramRemoveCommand("antigravity")).toBeNull();
    expect(getProgramRemoveCommand("opencode")).toBeNull();
    expect(getProgramRemoveCommand("other")).toBeNull();

    const now = Date.UTC(2026, 11, 26, 12, 0, 0);
    const owners = new Map([
      ["user-1", { name: "Nora", program: null }],
      ["agent-claude", { name: "Claude Code", program: "claude code" }],
      ["agent-codex", { name: "Codex", program: "codex" }],
    ]);

    // None
    expect(hasApiKeyOnlyConnection([], "claude code", owners, now)).toBe(false);
    expect(hasApiKeyOnlyConnection(undefined, "claude code", owners, now)).toBe(false);
    // API key not used over MCP
    expect(
      hasApiKeyOnlyConnection(
        [
          makeKey({ kind: "key", last_used_via: "api" }),
          makeKey({ kind: "key", last_used_via: null }),
        ],
        "claude code",
        owners,
        now,
      ),
    ).toBe(false);
    // API key belonging to another program
    expect(
      hasApiKeyOnlyConnection(
        [makeKey({ user_id: "agent-codex", kind: "key", last_used_via: "mcp" })],
        "claude code",
        owners,
        now,
      ),
    ).toBe(false);
    // API key only (agent match)
    expect(
      hasApiKeyOnlyConnection(
        [makeKey({ kind: "key", last_used_via: "mcp", last_used_at: now - 1_000 })],
        "claude code",
        owners,
        now,
      ),
    ).toBe(true);
    // API key only (client match on a personal key)
    expect(
      hasApiKeyOnlyConnection(
        [
          makeKey({
            user_id: "user-1",
            kind: "key",
            last_used_via: "mcp",
            last_used_client: "claude-code 2.1.0",
          }),
        ],
        "claude code",
        owners,
        now,
      ),
    ).toBe(true);
    // Both API key and browser connection
    expect(
      hasApiKeyOnlyConnection(
        [
          makeKey({ id: "k-old", kind: "key", last_used_via: "mcp" }),
          makeKey({ id: "k-new", kind: "browser", last_used_via: null }),
        ],
        "claude code",
        owners,
        now,
      ),
    ).toBe(false);
    // Revoked or expired API key
    expect(
      hasApiKeyOnlyConnection(
        [makeKey({ kind: "key", last_used_via: "mcp", revoked_at: now - 10 })],
        "claude code",
        owners,
        now,
      ),
    ).toBe(false);
    expect(
      hasApiKeyOnlyConnection(
        [makeKey({ kind: "key", last_used_via: "mcp", expires_at: now })],
        "claude code",
        owners,
        now,
      ),
    ).toBe(false);
    // Revoked browser connection alongside valid API key still counts as API-key-only
    expect(
      hasApiKeyOnlyConnection(
        [
          makeKey({ id: "k-old", kind: "key", last_used_via: "mcp" }),
          makeKey({ id: "k-rev", kind: "browser", revoked_at: now - 10 }),
        ],
        "claude code",
        owners,
        now,
      ),
    ).toBe(true);
    // "other" never reports API-key-only guidance
    expect(
      hasApiKeyOnlyConnection(
        [makeKey({ kind: "key", last_used_via: "mcp" })],
        "other",
        owners,
        now,
      ),
    ).toBe(false);
  });

  it("finds older connections with a wake key and newer connections without one for the same agent and program", () => {
    const now = Date.UTC(2026, 11, 27, 12, 0, 0);
    const owners = new Map([
      ["agent-claude", { name: "Claude Code", program: "claude code" }],
      ["agent-other", { name: "Claude Code", program: "claude code" }],
    ]);
    const oldConn = makeKey({
      id: "k-1",
      created_at: now - 3_000,
      last_used_client: "Claude Code 2.1.0",
    });
    const midConn = makeKey({
      id: "k-2",
      created_at: now - 2_000,
      last_used_client: "Claude Code 2.1.2",
    });
    const newConn = makeKey({
      id: "k-3",
      created_at: now - 1_000,
      last_used_client: "Claude Code 2.1.5",
    });
    const otherAgent = makeKey({
      id: "k-0",
      user_id: "agent-other",
      created_at: now - 4_000,
      last_used_client: "Claude Code 2.1.0",
    });
    const expired = makeKey({
      id: "k-exp",
      created_at: now - 5_000,
      expires_at: now,
      last_used_client: "Claude Code 2.1.0",
    });
    const list = [newConn, midConn, oldConn, otherAgent, expired];
    const wakeMap = new Map<string, boolean>([
      ["k-1", true],
      ["k-2", true],
      ["k-3", false],
      ["k-0", true],
      ["k-exp", true],
    ]);

    // Returns the newest older active connection of the same agent and program that has a wake key.
    expect(findOlderWakeConnection(newConn, list, wakeMap, owners, now)).toBe(midConn);
    // Silent while loading (status undefined).
    expect(
      findOlderWakeConnection(newConn, list, new Map([["k-1", true]]), owners, now),
    ).toBeNull();
    // Silent when active has a wake key.
    expect(findOlderWakeConnection(midConn, list, wakeMap, owners, now)).toBeNull();
    // Silent when only another agent or an expired connection has a wake key.
    expect(
      findOlderWakeConnection(
        newConn,
        [newConn, otherAgent, expired],
        new Map([
          ["k-3", false],
          ["k-0", true],
          ["k-exp", true],
        ]),
        owners,
        now,
      ),
    ).toBeNull();
    // When active has a wake key, finds the newest newer connection of the same agent without one.
    expect(findNewerMissingWakeConnection(midConn, list, wakeMap, owners, now)).toBe(newConn);
    expect(findNewerMissingWakeConnection(newConn, list, wakeMap, owners, now)).toBeNull();

    // Replaced browser connections (same agent, kind browser, same computer name, revoked when
    // the successor was created) count, including chains, while purposeful disconnects do not.
    const r1 = makeKey({
      id: "r-1",
      name: "Mac",
      created_at: now - 6_000,
      revoked_at: now - 4_000,
      last_used_client: "Claude Code 2.1.0",
    });
    const r2 = makeKey({
      id: "r-2",
      name: "Mac",
      created_at: now - 4_000,
      revoked_at: now - 2_000,
      last_used_client: "Claude Code 2.1.2",
    });
    const r3 = makeKey({
      id: "r-3",
      name: "Mac",
      created_at: now - 2_000,
      last_used_client: "Claude Code 2.1.5",
    });
    const rKeys = [r3, r2, r1];
    const rWake = new Map<string, boolean>([
      ["r-1", true],
      ["r-2", false],
      ["r-3", false],
    ]);
    expect(findReplacedBrowserConnections([r3], rKeys, owners, now).map((k) => k.id)).toEqual([
      "r-2",
      "r-1",
    ]);
    expect(findOlderWakeConnection(r3, rKeys, rWake, owners, now)).toBe(r1);
    expect(findLostWakeConnections([r3], rKeys, rWake, owners, now)).toEqual([
      { connection: r3, older: r1 },
    ]);

    const manualRev = makeKey({
      id: "m-1",
      name: "Mac",
      created_at: now - 6_000,
      revoked_at: now - 5_000,
      last_used_client: "Claude Code 2.1.0",
    });
    const afterRev = makeKey({
      id: "m-2",
      name: "Mac",
      created_at: now - 2_000,
      last_used_client: "Claude Code 2.1.5",
    });
    expect(findReplacedBrowserConnections([afterRev], [afterRev, manualRev], owners, now)).toEqual(
      [],
    );
    expect(
      findOlderWakeConnection(
        afterRev,
        [afterRev, manualRev],
        new Map([
          ["m-1", true],
          ["m-2", false],
        ]),
        owners,
        now,
      ),
    ).toBeNull();

    // A known program in last_used_client overrides the agent's own program, and HTTP libraries
    // never fall back to the agent's program.
    const codexOld = makeKey({
      id: "cx-old",
      kind: "key",
      last_used_via: "mcp",
      last_used_client: "Codex 1.0",
      created_at: now - 3_000,
    });
    const codexNew = makeKey({
      id: "cx-new",
      kind: "key",
      last_used_via: "mcp",
      last_used_client: "Codex 2.0",
      created_at: now - 1_000,
    });
    const claudeKey = makeKey({
      id: "cc-new",
      kind: "key",
      last_used_via: "mcp",
      last_used_client: "Claude Code 2.1.5",
      created_at: now - 500,
    });
    const curlKey = makeKey({
      id: "curl-k",
      kind: "key",
      last_used_via: "mcp",
      last_used_client: "curl 8.7.1",
      created_at: now - 200,
    });
    const mixed = [curlKey, claudeKey, codexNew, codexOld];
    const mixedWake = new Map<string, boolean>([
      ["cx-old", true],
      ["cx-new", false],
      ["cc-new", false],
      ["curl-k", false],
    ]);
    expect(findWakeConnections(mixed, "claude code", owners, now).map((k) => k.id)).toEqual([
      "cc-new",
    ]);
    expect(findOlderWakeConnection(claudeKey, mixed, mixedWake, owners, now)).toBeNull();
    expect(findWakeConnections(mixed, "codex", owners, now).map((k) => k.id)).toEqual([
      "cx-new",
      "cx-old",
    ]);
    expect(findOlderWakeConnection(codexNew, mixed, mixedWake, owners, now)).toBe(codexOld);
    expect(findOlderWakeConnection(curlKey, mixed, mixedWake, owners, now)).toBeNull();

    // Browser sign-ins whose last call was an HTTP library (e.g. curl after a file transfer)
    // still fall back to the agent's program, while a different known program still wins and
    // an unknown non-HTTP client still returns null.
    const browserCurlOld = makeKey({
      id: "bc-old",
      name: "Mac",
      kind: "browser",
      created_at: now - 4_000,
      revoked_at: now - 1_000,
      last_used_client: "curl 8.7.1",
    });
    const browserCurlNew = makeKey({
      id: "bc-new",
      name: "Mac",
      kind: "browser",
      created_at: now - 1_000,
      last_used_client: "curl 8.7.1",
    });
    const browserCodex = makeKey({
      id: "bc-codex",
      name: "Desk",
      kind: "browser",
      created_at: now - 2_000,
      last_used_client: "Codex 1.0",
    });
    const browserUnknown = makeKey({
      id: "bc-unknown",
      name: "Box",
      kind: "browser",
      created_at: now - 500,
      last_used_client: "custom-client 1.0",
    });
    const browserSet = [browserCurlNew, browserCurlOld, browserCodex, browserUnknown, curlKey];
    const browserWake = new Map<string, boolean>([
      ["bc-old", true],
      ["bc-new", false],
      ["bc-codex", true],
      ["bc-unknown", false],
      ["curl-k", true],
    ]);
    expect(findWakeConnections(browserSet, "claude code", owners, now).map((k) => k.id)).toEqual([
      "bc-new",
    ]);
    expect(findWakeConnections(browserSet, "codex", owners, now).map((k) => k.id)).toEqual([
      "bc-codex",
    ]);
    expect(
      findReplacedBrowserConnections([browserCurlNew], browserSet, owners, now).map((k) => k.id),
    ).toEqual(["bc-old"]);
    expect(findOlderWakeConnection(browserCurlNew, browserSet, browserWake, owners, now)).toBe(
      browserCurlOld,
    );
    expect(findOlderWakeConnection(curlKey, browserSet, browserWake, owners, now)).toBeNull();
  });
});

describe("/settings/connect", () => {
  it("selects a program from ?program= and does not mark Antigravity as recommended", async () => {
    mockApi({ ...baseRoutes, "GET /me/api-keys": [] });
    renderApp("/settings/connect?program=codex");

    const codexTab = await screen.findByRole("tab", { name: "Codex" });
    expect(codexTab).toHaveAttribute("aria-selected", "true");
    expect(screen.getByText(/codex mcp add kura --url/)).toBeInTheDocument();

    const antigravityTab = screen.getByRole("tab", { name: "Antigravity" });
    expect(antigravityTab.textContent?.toLowerCase()).not.toContain("recommended");

    await userEvent.click(antigravityTab);
    expect(await screen.findByText(/serverUrl/)).toBeInTheDocument();
    expect(screen.getByText(/View raw config/)).toBeInTheDocument();
    expect(screen.getByText(/paste the code shown in the browser/)).toBeInTheDocument();
    expect(lastConnectProgram.get()).toBe("antigravity");

    await userEvent.click(screen.getByRole("tab", { name: "Other" }));
    expect(await screen.findByRole("link", { name: "API key" })).toHaveAttribute(
      "href",
      "/settings/api-keys",
    );
  });

  it("remembers the last selected program when ?program is omitted", async () => {
    lastConnectProgram.set("opencode");
    mockApi({ ...baseRoutes, "GET /me/api-keys": [] });
    renderApp("/settings/connect");

    const tab = await screen.findByRole("tab", { name: "OpenCode" });
    expect(tab).toHaveAttribute("aria-selected", "true");
    expect(screen.getByText(/opencode mcp auth kura/)).toBeInTheDocument();
    expect(screen.getByText(/"codemode": false/)).toBeInTheDocument();
  });

  it("moves through waiting, allowed, and connected states and links to connected programs", async () => {
    let keysResponse: ApiKey[] = [];
    mockApi({
      ...baseRoutes,
      "GET /me/api-keys": () => keysResponse,
    });
    const { queryClient } = renderApp("/settings/connect");

    expect(await screen.findByRole("status")).toHaveTextContent("Waiting for Claude Code…");

    // Captured after ConnectRoute mounted so created_at is strictly after its openedAt.
    const createdAt = Date.now() + 1_000;
    keysResponse = [makeKey({ created_at: createdAt, last_used_via: null })];
    await act(async () => {
      await queryClient.invalidateQueries({ queryKey: ["account", "api-keys", "connect"] });
    });
    await waitFor(() =>
      expect(screen.getByRole("status")).toHaveTextContent("Allowed. Waiting for its first call…"),
    );

    keysResponse = [
      makeKey({ created_at: createdAt, last_used_via: "mcp", last_used_at: createdAt + 100 }),
    ];
    await act(async () => {
      await queryClient.invalidateQueries({ queryKey: ["account", "api-keys", "connect"] });
    });
    await waitFor(() =>
      expect(screen.getByRole("status")).toHaveTextContent(
        "Connected. Claude Code can work with your issues now.",
      ),
    );
    expect(
      within(screen.getByRole("status")).getByRole("link", { name: "Connected programs" }),
    ).toHaveAttribute("href", "/settings/w/acme/connected-programs");
  });

  it("polls every 3s while visible, pauses when hidden, and stops after 10 minutes", async () => {
    vi.useFakeTimers({ shouldAdvanceTime: false });
    const start = Date.now();
    vi.setSystemTime(start);
    const calls = mockApi({
      ...baseRoutes,
      "GET /me/api-keys": [],
    });

    const apiKeyCalls = () => calls.filter((call) => call.path === "/me/api-keys").length;

    renderApp("/settings/connect");
    await act(async () => {
      await Promise.resolve();
      await Promise.resolve();
    });
    // Wait for lazy screen to finish loading under fake timers.
    for (let i = 0; i < 20 && apiKeyCalls() === 0; i++) {
      await act(async () => {
        await vi.advanceTimersByTimeAsync(50);
      });
    }
    expect(apiKeyCalls()).toBeGreaterThanOrEqual(1);
    const afterLoad = apiKeyCalls();

    await act(async () => {
      await vi.advanceTimersByTimeAsync(3_000);
    });
    expect(apiKeyCalls()).toBe(afterLoad + 1);

    // Hide tab: no polling should happen while hidden.
    Object.defineProperty(document, "visibilityState", {
      value: "hidden",
      configurable: true,
    });
    await act(async () => {
      document.dispatchEvent(new Event("visibilitychange"));
      await vi.advanceTimersByTimeAsync(9_000);
    });
    expect(apiKeyCalls()).toBe(afterLoad + 1);

    // Show tab again before 10 minutes: resumes and refetches.
    Object.defineProperty(document, "visibilityState", {
      value: "visible",
      configurable: true,
    });
    await act(async () => {
      document.dispatchEvent(new Event("visibilitychange"));
    });
    const afterResume = apiKeyCalls();
    expect(afterResume).toBeGreaterThan(afterLoad + 1);

    // Advance past the 10-minute cap: stops polling and shows Check again button.
    await act(async () => {
      await vi.advanceTimersByTimeAsync(10 * 60_000);
    });
    const afterStop = apiKeyCalls();
    expect(screen.getByRole("button", { name: "Check again" })).toBeInTheDocument();

    await act(async () => {
      await vi.advanceTimersByTimeAsync(9_000);
    });
    expect(apiKeyCalls()).toBe(afterStop);

    // Clicking Check again resumes polling with an immediate fetch.
    vi.useRealTimers();
    const user = userEvent.setup();
    await user.click(screen.getByRole("button", { name: "Check again" }));
    await waitFor(() => expect(apiKeyCalls()).toBeGreaterThan(afterStop));
  });

  it("shows the setup command only when a wake key exists", async () => {
    let exists = false;
    mockApi({
      ...baseRoutes,
      "GET /me/api-keys": [makeKey({ id: "conn-1" })],
      "GET /me/api-keys/conn-1/wake-key": () =>
        exists
          ? {
              exists: true,
              connection_id: "conn-1",
              id: "wk-1",
              prefix: "kura_wk_abc",
              last_used_at: null,
              created_at: 1,
            }
          : { exists: false, connection_id: "conn-1" },
      "POST /me/api-keys/conn-1/wake-key": () => {
        exists = true;
        return {
          exists: true,
          connection_id: "conn-1",
          id: "wk-1",
          prefix: "kura_wk_abc",
          token: "kura_wk_abcdef123456",
          last_used_at: null,
          created_at: 1,
        };
      },
      "DELETE /me/api-keys/conn-1/wake-key": () => {
        exists = false;
        return undefined;
      },
    });

    renderApp("/settings/connect?program=claude-code");

    const createBtn = await screen.findByRole("button", { name: "Create wake key" });
    expect(
      screen.getByText(/A folder without a repository, or with one that no project lists/),
    ).toBeInTheDocument();
    expect(screen.getByRole("link", { name: "Project settings → Code" })).toHaveAttribute(
      "href",
      "/w/acme/projects",
    );
    expect(screen.queryByText(/\/hooks\/setup\.sh/)).not.toBeInTheDocument();
    expect(
      screen.queryByText(
        "Run this once in the terminal. It asks for the key above. To update an existing setup, run it again and press Enter to keep your key.",
      ),
    ).not.toBeInTheDocument();

    const user = userEvent.setup();
    await user.click(createBtn);

    expect(await screen.findByText("kura_wk_abcdef123456")).toBeInTheDocument();
    expect(
      screen.getByText(
        "Run this once in the terminal. It asks for the key above. To update an existing setup, run it again and press Enter to keep your key.",
      ),
    ).toBeInTheDocument();
    expect(screen.getByText(/\/hooks\/setup\.sh/)).toBeInTheDocument();

    await user.click(screen.getByRole("button", { name: "Remove" }));
    await waitFor(() => expect(screen.queryByText(/\/hooks\/setup\.sh/)).not.toBeInTheDocument());
  });

  it("guides API-key-only users to remove the old entry and sign in through the browser", async () => {
    let keysResponse: ApiKey[] = [
      makeKey({
        id: "old-key",
        kind: "key",
        last_used_via: "mcp",
        last_used_at: Date.now() - 60_000,
      }),
      makeKey({
        id: "codex-key",
        user_id: "agent-codex",
        kind: "key",
        last_used_via: "mcp",
        last_used_at: Date.now() - 60_000,
      }),
      makeKey({
        id: "oc-key",
        user_id: "user-1",
        kind: "key",
        last_used_via: "mcp",
        last_used_client: "opencode 1.2.0",
      }),
      makeKey({
        id: "ag-key",
        user_id: "user-1",
        kind: "key",
        last_used_via: "mcp",
        last_used_client: "antigravity 1.0.0",
      }),
    ];
    mockApi({
      ...baseRoutes,
      "GET /me/api-keys": () => keysResponse,
      "GET /me/api-keys/new-browser/wake-key": { exists: false, connection_id: "new-browser" },
      "GET /me/api-keys/old-key/wake-key": { exists: false, connection_id: "old-key" },
      "GET /me/api-keys/codex-key/wake-key": { exists: false, connection_id: "codex-key" },
      "GET /me/api-keys/oc-key/wake-key": { exists: false, connection_id: "oc-key" },
    });

    const { queryClient } = renderApp("/settings/connect?program=claude-code");
    expect(await screen.findByText("claude mcp remove kura -s user")).toBeInTheDocument();
    const removeEl = screen.getByText("claude mcp remove kura -s user");
    const addEl = screen.getByText(/claude mcp add --transport http --scope user kura/);
    expect(removeEl.compareDocumentPosition(addEl) & Node.DOCUMENT_POSITION_FOLLOWING).toBeTruthy();
    expect(
      screen.getByText(/Disconnect the old API key last, after step 3 shows “Connected”\./),
    ).toBeInTheDocument();
    // What works with an API key can be woken too.
    expect(await screen.findByRole("button", { name: "Create wake key" })).toBeInTheDocument();

    const user = userEvent.setup();
    await user.click(screen.getByRole("tab", { name: "Codex" }));
    expect(await screen.findByText("codex mcp remove kura")).toBeInTheDocument();
    // What works with an API key can be woken too.
    expect(await screen.findByRole("button", { name: "Create wake key" })).toBeInTheDocument();

    await user.click(screen.getByRole("tab", { name: "OpenCode" }));
    expect(
      await screen.findByText(/remove any Authorization header or oauth: false\./),
    ).toBeInTheDocument();

    await user.click(screen.getByRole("tab", { name: "Antigravity" }));
    expect(await screen.findByText(/remove any Authorization header\./)).toBeInTheDocument();

    // Once a browser connection exists for Claude Code, the API-key-only hints disappear.
    await user.click(screen.getByRole("tab", { name: "Claude Code" }));
    keysResponse = [
      ...keysResponse,
      makeKey({ id: "new-browser", kind: "browser", created_at: Date.now() + 1_000 }),
    ];
    await act(async () => {
      await queryClient.invalidateQueries({ queryKey: ["account", "api-keys", "connect"] });
    });
    expect(await screen.findByRole("button", { name: "Create wake key" })).toBeInTheDocument();
    expect(screen.queryByText("claude mcp remove kura -s user")).not.toBeInTheDocument();
    expect(
      screen.queryByText(/Disconnect the old API key last, after step 3 shows “Connected”\./),
    ).not.toBeInTheDocument();
  });

  it("shows the creation day on each connection option in step 4", async () => {
    const firstDate = new Date(2026, 11, 18, 10, 0, 0).getTime();
    const secondDate = new Date(2026, 11, 26, 10, 0, 0).getTime();
    mockApi({
      ...baseRoutes,
      "GET /me/api-keys": [
        makeKey({ id: "conn-1", name: "Mac", kind: "browser", created_at: firstDate }),
        makeKey({ id: "conn-2", name: "Mac", kind: "browser", created_at: secondDate }),
      ],
      "GET /me/api-keys/conn-1/wake-key": { exists: false, connection_id: "conn-1" },
      "GET /me/api-keys/conn-2/wake-key": { exists: false, connection_id: "conn-2" },
    });

    renderApp("/settings/connect?program=claude-code");
    const select = await screen.findByLabelText("Connection");
    const options = within(select).getAllByRole("option");
    expect(options).toHaveLength(2);
    expect(options[0]).toHaveTextContent(/Mac · .*18/);
    expect(options[1]).toHaveTextContent(/Mac · .*26/);
    expect(screen.queryByText(/while an older one/)).not.toBeInTheDocument();
  });

  it("warns when a newer connection lacks a wake key while an older one has one", async () => {
    const oldDate = new Date(2026, 11, 18, 10, 0, 0).getTime();
    const newDate = new Date(2026, 11, 26, 10, 0, 0).getTime();
    let newExists = false;
    mockApi({
      ...baseRoutes,
      "GET /me/api-keys": [
        makeKey({ id: "conn-new", name: "Laptop", kind: "browser", created_at: newDate }),
        makeKey({ id: "conn-old", name: "Desk", kind: "browser", created_at: oldDate }),
      ],
      "GET /me/api-keys/conn-old/wake-key": {
        exists: true,
        connection_id: "conn-old",
        id: "wk-old",
        prefix: "kura_wk_old",
        last_used_at: null,
        created_at: oldDate,
      },
      "GET /me/api-keys/conn-new/wake-key": () =>
        newExists
          ? {
              exists: true,
              connection_id: "conn-new",
              id: "wk-new",
              prefix: "kura_wk_new",
              last_used_at: null,
              created_at: newDate,
            }
          : { exists: false, connection_id: "conn-new" },
      "POST /me/api-keys/conn-new/wake-key": () => {
        newExists = true;
        return {
          exists: true,
          connection_id: "conn-new",
          id: "wk-new",
          prefix: "kura_wk_new",
          token: "kura_wk_newtoken123456",
          last_used_at: null,
          created_at: newDate,
        };
      },
    });

    renderApp("/settings/connect?program=claude-code");
    expect(
      await screen.findByText(
        /This connection has no wake key, while an older one \(Desk · .*18\) has one\./,
      ),
    ).toBeInTheDocument();

    // Switching to the older connection hides the warning and offers a link back to the newer one.
    const user = userEvent.setup();
    await user.selectOptions(screen.getByLabelText("Connection"), "conn-old");
    expect(screen.queryByText(/while an older one/)).not.toBeInTheDocument();
    expect(
      await screen.findByText(/A newer connection \(Laptop · .*26\) has no wake key\./),
    ).toBeInTheDocument();

    await user.click(screen.getByRole("button", { name: "Select it" }));
    expect(
      await screen.findByText(
        /This connection has no wake key, while an older one \(Desk · .*18\) has one\./,
      ),
    ).toBeInTheDocument();

    // Creating a wake key for the newer connection clears the warning and shows the setup command.
    await user.click(screen.getByRole("button", { name: "Create wake key" }));
    expect(await screen.findByText("kura_wk_newtoken123456")).toBeInTheDocument();
    expect(screen.getByText(/\/hooks\/setup\.sh/)).toBeInTheDocument();
    expect(screen.queryByText(/while an older one/)).not.toBeInTheDocument();
  });

  it("warns when a browser sign-in replaced an older connection with a wake key", async () => {
    const oldDate = new Date(2026, 11, 18, 10, 0, 0).getTime();
    const newDate = new Date(2026, 11, 26, 10, 0, 0).getTime();
    const calls = mockApi({
      ...baseRoutes,
      "GET /me/api-keys": [
        makeKey({
          id: "conn-new",
          name: "Mac",
          kind: "browser",
          created_at: newDate,
          last_used_client: "Claude Code 2.1.5",
        }),
        makeKey({
          id: "conn-old",
          name: "Mac",
          kind: "browser",
          created_at: oldDate,
          revoked_at: newDate,
          last_used_client: "Claude Code 2.1.0",
        }),
      ],
      "GET /me/api-keys/conn-old/wake-key": {
        exists: true,
        connection_id: "conn-old",
        id: "wk-old",
        prefix: "kura_wk_old",
        last_used_at: null,
        created_at: oldDate,
      },
      "GET /me/api-keys/conn-new/wake-key": { exists: false, connection_id: "conn-new" },
    });

    renderApp("/settings/connect?program=claude-code");
    expect(
      await screen.findByText(
        /This connection has no wake key, while an older one \(Mac · .*18\) has one\./,
      ),
    ).toBeInTheDocument();
    expect(
      calls.some((call) => call.path === "/me/api-keys" && call.query.revoked === "true"),
    ).toBe(true);
  });

  it("keeps a browser connection whose last call was curl in step 4 and still warns about its lost hook", async () => {
    const oldDate = new Date(2026, 11, 18, 10, 0, 0).getTime();
    const newDate = new Date(2026, 11, 26, 10, 0, 0).getTime();
    mockApi({
      ...baseRoutes,
      "GET /me/api-keys": [
        makeKey({
          id: "conn-new",
          name: "Mac",
          kind: "browser",
          created_at: newDate,
          last_used_via: "mcp",
          last_used_client: "curl 8.7.1",
        }),
        makeKey({
          id: "conn-old",
          name: "Mac",
          kind: "browser",
          created_at: oldDate,
          revoked_at: newDate,
          last_used_via: "mcp",
          last_used_client: "curl 8.7.1",
        }),
        makeKey({
          id: "curl-script",
          name: "Script",
          kind: "key",
          created_at: oldDate - 1_000,
          last_used_via: "mcp",
          last_used_client: "curl 8.7.1",
        }),
      ],
      "GET /me/api-keys/conn-old/wake-key": {
        exists: true,
        connection_id: "conn-old",
        id: "wk-old",
        prefix: "kura_wk_old",
        last_used_at: null,
        created_at: oldDate,
      },
      "GET /me/api-keys/conn-new/wake-key": { exists: false, connection_id: "conn-new" },
      "GET /me/api-keys/curl-script/wake-key": { exists: true, connection_id: "curl-script" },
    });

    renderApp("/settings/connect?program=claude-code");
    expect(await screen.findByRole("button", { name: "Create wake key" })).toBeInTheDocument();
    expect(
      await screen.findByText(
        /This connection has no wake key, while an older one \(Mac · .*18\) has one\./,
      ),
    ).toBeInTheDocument();
    expect(screen.queryByLabelText("Connection")).not.toBeInTheDocument();
  });

  it("matches keys by last_used_client so Codex keys on a Claude Code agent show on Codex", async () => {
    const oldDate = new Date(2026, 11, 18, 10, 0, 0).getTime();
    const newDate = new Date(2026, 11, 26, 10, 0, 0).getTime();
    const sharedRoutes = {
      ...baseRoutes,
      "GET /me/api-keys": [
        makeKey({
          id: "claude-new",
          name: "Claude Key",
          kind: "key",
          last_used_via: "mcp",
          last_used_client: "Claude Code 2.1.5",
          created_at: newDate,
        }),
        makeKey({
          id: "codex-new",
          name: "Codex New",
          kind: "key",
          last_used_via: "mcp",
          last_used_client: "Codex 2.0",
          created_at: newDate - 1_000,
        }),
        makeKey({
          id: "codex-old",
          name: "Codex Old",
          kind: "key",
          last_used_via: "mcp",
          last_used_client: "Codex 1.0",
          created_at: oldDate,
        }),
      ],
      "GET /me/api-keys/claude-new/wake-key": { exists: false, connection_id: "claude-new" },
      "GET /me/api-keys/codex-new/wake-key": { exists: false, connection_id: "codex-new" },
      "GET /me/api-keys/codex-old/wake-key": {
        exists: true,
        connection_id: "codex-old",
        id: "wk-codex-old",
        prefix: "kura_wk_old",
        last_used_at: null,
        created_at: oldDate,
      },
    };

    // Case 1: no false warning on Claude Code tab.
    mockApi(sharedRoutes);
    const { unmount } = renderApp("/settings/connect?program=claude-code");
    expect(await screen.findByRole("button", { name: "Create wake key" })).toBeInTheDocument();
    expect(screen.queryByLabelText("Connection")).not.toBeInTheDocument();
    expect(screen.queryByText(/while an older one/)).not.toBeInTheDocument();
    unmount();

    // Case 2: Codex tab shows both Codex keys and warns about the lost hook (no dead end).
    mockApi(sharedRoutes);
    renderApp("/settings/connect?program=codex");
    expect(
      await screen.findByText(
        /This connection has no wake key, while an older one \(Codex Old · .*18\) has one\./,
      ),
    ).toBeInTheDocument();
    const select = screen.getByLabelText("Connection");
    const options = within(select).getAllByRole("option");
    expect(options).toHaveLength(2);
    expect(options[0]).toHaveTextContent(/Codex New/);
    expect(options[1]).toHaveTextContent(/Codex Old/);
  });

  it("finds a lost hook on another agent and distinguishes equal names by workspace", async () => {
    const oldDate = new Date(2026, 11, 18, 10, 0, 0).getTime();
    const betaNewDate = new Date(2026, 11, 25, 10, 0, 0).getTime();
    const acmeDate = new Date(2026, 11, 26, 10, 0, 0).getTime();
    let betaNewExists = false;

    mockApi({
      ...baseRoutes,
      "GET /workspaces": [
        makeWorkspace({ id: "w1", slug: "acme", name: "Acme" }),
        makeWorkspace({ id: "w2", slug: "beta", name: "Beta" }),
      ],
      "GET /workspaces/w2/projects": [],
      "GET /workspaces/w2/members": [
        {
          user: makeUser({ id: "user-1", name: "Nora" }),
          role: "owner",
          limited: false,
          project_ids: [],
          joined_at: 1,
        },
        {
          user: makeUser({
            id: "agent-claude-beta",
            kind: "agent",
            agent_type: "program",
            owner_id: "user-1",
            owner_name: "Nora",
            program: "claude code",
            name: "Claude Code",
          }),
          role: "member",
          limited: false,
          project_ids: [],
          joined_at: 1,
        },
      ],
      "GET /me/api-keys": [
        makeKey({
          id: "acme-conn",
          user_id: "agent-claude",
          name: "Mac",
          kind: "browser",
          created_at: acmeDate,
          last_used_client: "Claude Code 2.1.5",
        }),
        makeKey({
          id: "beta-new",
          user_id: "agent-claude-beta",
          name: "Mac",
          kind: "browser",
          created_at: betaNewDate,
          last_used_client: "Claude Code 2.1.5",
        }),
        makeKey({
          id: "beta-old",
          user_id: "agent-claude-beta",
          name: "Mac",
          kind: "browser",
          created_at: oldDate,
          revoked_at: betaNewDate,
          last_used_client: "Claude Code 2.1.0",
        }),
      ],
      "GET /me/api-keys/acme-conn/wake-key": {
        exists: true,
        connection_id: "acme-conn",
        id: "wk-acme",
        prefix: "kura_wk_acme",
        last_used_at: null,
        created_at: acmeDate,
      },
      "GET /me/api-keys/beta-old/wake-key": {
        exists: true,
        connection_id: "beta-old",
        id: "wk-beta-old",
        prefix: "kura_wk_old",
        last_used_at: null,
        created_at: oldDate,
      },
      "GET /me/api-keys/beta-new/wake-key": () =>
        betaNewExists
          ? {
              exists: true,
              connection_id: "beta-new",
              id: "wk-beta-new",
              prefix: "kura_wk_new",
              last_used_at: null,
              created_at: betaNewDate,
            }
          : { exists: false, connection_id: "beta-new" },
      "POST /me/api-keys/beta-new/wake-key": () => {
        betaNewExists = true;
        return {
          exists: true,
          connection_id: "beta-new",
          id: "wk-beta-new",
          prefix: "kura_wk_new",
          token: "kura_wk_betatoken123456",
          last_used_at: null,
          created_at: betaNewDate,
        };
      },
    });

    renderApp("/settings/connect?program=claude-code");
    // Auto-selects Beta's affected connection instead of Acme's newer connection.
    expect(
      await screen.findByText(
        /This connection has no wake key, while an older one \(Mac · Beta · .*18\) has one\./,
      ),
    ).toBeInTheDocument();
    const select = screen.getByLabelText("Connection");
    expect(select).toHaveValue("beta-new");
    const options = within(select).getAllByRole("option");
    expect(options).toHaveLength(2);
    expect(options[0]).toHaveTextContent(/Mac · Acme · .*26/);
    expect(options[1]).toHaveTextContent(/Mac · Beta · .*25/);

    // Switching to Acme still surfaces Beta's lost hook with "Select it".
    const user = userEvent.setup();
    await user.selectOptions(select, "acme-conn");
    expect(
      await screen.findByText(
        /Another connection \(Mac · Beta · .*25\) has no wake key, while an older one \(Mac · Beta · .*18\) has one\./,
      ),
    ).toBeInTheDocument();
    await user.click(screen.getByRole("button", { name: "Select it" }));
    expect(select).toHaveValue("beta-new");

    // Creating a wake key keeps Beta selected so the one-time token and setup command stay visible.
    await user.click(screen.getByRole("button", { name: "Create wake key" }));
    expect(await screen.findByText("kura_wk_betatoken123456")).toBeInTheDocument();
    expect(select).toHaveValue("beta-new");
    expect(screen.queryByText(/while an older one/)).not.toBeInTheDocument();
  });
});

describe("entry points and documentation servers rename", () => {
  it("opens the Documentation servers page", async () => {
    mockApi({ ...baseRoutes, "GET /me/mcp-servers": [] });
    renderApp("/settings/mcp-servers");

    expect(
      await screen.findByRole("heading", { level: 1, name: "Documentation servers" }),
    ).toBeInTheDocument();
  });

  it("links to Connect a program from API keys and workspace agents empty state", async () => {
    mockApi({ ...baseRoutes, "GET /me/api-keys": [] });
    const keysView = renderApp("/settings/api-keys");
    await screen.findByRole("heading", { level: 1, name: "API keys" });
    expect(
      within(screen.getByRole("main")).getByRole("link", { name: "Connect a program" }),
    ).toHaveAttribute("href", "/settings/connect");
    keysView.unmount();

    mockApi({
      ...baseRoutes,
      "GET /me/api-keys": [],
      "GET /workspaces/w1/connections": [],
      "GET /workspaces/w1/members": [
        {
          user: makeUser({ id: "user-1", name: "Nora" }),
          role: "owner",
          limited: false,
          project_ids: [],
          joined_at: 1,
        },
      ],
    });
    renderApp("/settings/w/acme/connected-programs");
    await screen.findByRole("heading", { level: 1, name: "Connected programs" });
    expect(
      await within(screen.getByRole("main")).findByRole("link", { name: "Connect a program" }),
    ).toHaveAttribute("href", "/settings/connect");
  });
});
