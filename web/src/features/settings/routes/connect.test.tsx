import { act, screen, waitFor, within } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { afterEach, describe, expect, it, vi } from "vitest";
import type { ApiKey } from "@/api/types";
import { instance, makeAccount, makeUser, makeWorkspace } from "@/test/fixtures";
import { mockApi } from "@/test/mock-api";
import { renderApp } from "@/test/render";
import {
  getProgramHookInstructions,
  getProgramInstructions,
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
      screen.queryByText("Run this once in the terminal. It asks for the key above."),
    ).not.toBeInTheDocument();

    const user = userEvent.setup();
    await user.click(createBtn);

    expect(await screen.findByText("kura_wk_abcdef123456")).toBeInTheDocument();
    expect(
      screen.getByText("Run this once in the terminal. It asks for the key above."),
    ).toBeInTheDocument();
    expect(screen.getByText(/\/hooks\/setup\.sh/)).toBeInTheDocument();

    await user.click(screen.getByRole("button", { name: "Remove" }));
    await waitFor(() => expect(screen.queryByText(/\/hooks\/setup\.sh/)).not.toBeInTheDocument());
  });
});

describe("entry points and documentation servers rename", () => {
  it("renames MCP servers to Documentation servers with runner wording", async () => {
    mockApi({ ...baseRoutes, "GET /me/mcp-servers": [] });
    renderApp("/settings/mcp-servers");

    expect(
      await screen.findByRole("heading", { level: 1, name: "Documentation servers" }),
    ).toBeInTheDocument();
    expect(
      screen.getByText("External servers that agents on a runner read documentation from."),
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
