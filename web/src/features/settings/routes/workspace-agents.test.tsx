import { screen, within } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import type { ApiKey, Connection, Member, WorkspaceAgent } from "@/api/types";
import { setLocale } from "@/i18n";
import { makeUser } from "@/test/fixtures";
import { renderWithClient } from "@/test/render";
import { RevokeDialog } from "../components/api-keys";
import { recentlyUsedMs, revokeHintText, wasRecentlyUsed } from "../components/key-parts";
import WorkspaceAgentsRoute from "./workspace-agents";
import WorkspaceConnectedProgramsRoute from "./workspace-connected-programs";

let mockAgents: WorkspaceAgent[] = [];
let mockConnections: Connection[] = [];
let mockMembers: Member[] = [];

vi.mock(import("@tanstack/react-router"), async (importOriginal) => {
  const actual = await importOriginal();
  return {
    ...actual,
    Link: (({ children, to }: { children?: React.ReactNode; to: string }) => (
      <a href={to}>{children}</a>
    )) as typeof actual.Link,
    useNavigate: (() => vi.fn()) as typeof actual.useNavigate,
    useParams: (() => ({ slug: "hq" })) as typeof actual.useParams,
    useLocation: (() => ({ pathname: "/settings/w/hq/agents" })) as typeof actual.useLocation,
  };
});

vi.mock("@/features/shell", () => ({
  useWorkspace: () => ({ id: "ws", slug: "hq", name: "HQ", role: "owner" }),
}));

vi.mock("@/features/shell/scope", () => ({
  useKnownWorkspace: () => ({ id: "ws", slug: "hq", name: "HQ", role: "owner" }),
  useKnownProject: () => undefined,
  useOptionalProject: () => undefined,
}));

vi.mock("@/features/planning/usage-report", () => ({
  WorkspaceUsage: () => null,
}));

vi.mock("@/api/runners", () => ({
  useRunners: () => ({ isPending: false, data: [{ id: "r1", name: "VPS", online: true }] }),
}));

vi.mock("@/api/projects", () => ({
  useProjects: () => ({
    data: [{ id: "p1", key: "KUR", name: "Kura", workspace_id: "ws" }],
  }),
}));

vi.mock("@/api/account", () => ({
  useAccount: () => makeUser({ id: "u-nora", name: "Nora" }),
  useUpdateApiKey: () => ({ mutateAsync: vi.fn(), isPending: false, error: null }),
  useRevokeApiKey: () => ({ mutateAsync: vi.fn(), isPending: false, error: null }),
}));

vi.mock("@/api/members", () => ({
  useWorkspaceAccess: () => ({ writeShared: true, manage: true }),
  useWorkspaceAgents: () => ({
    isPending: false,
    isError: false,
    data: mockAgents,
    refetch: vi.fn(),
  }),
  useWorkspaceConnections: () => ({
    isPending: false,
    isError: false,
    data: mockConnections,
    refetch: vi.fn(),
  }),
  useMembers: () => ({ isPending: false, data: mockMembers }),
  useRenameAgent: () => ({ mutateAsync: vi.fn(), isPending: false, error: null }),
  useRemoveMember: () => ({ mutateAsync: vi.fn(), isPending: false, error: null }),
  namesOf: () => [],
}));

describe("Workspace Agents and Connected programs", () => {
  afterEach(() => {
    vi.useRealTimers();
  });

  beforeEach(() => {
    setLocale("en");
    mockMembers = [];
    mockAgents = [
      {
        id: "ag-1",
        name: "Kura Agent",
        owner_id: "u-nora",
        owner_name: "Nora",
        own: true,
        avatar_file_id: null,
        role: "member",
        paused_at: null,
        disabled_at: null,
        program: "claude code",
        model: "Opus 4.6",
        fallback_program: "",
        fallback_model: "",
        runner_id: "r1",
        runner_name: "VPS",
        runner_online: true,
        projects: [{ id: "p1", key: "KUR", name: "Kura" }],
        now: { kind: "working", issue_key: "KUR-150", project_key: "KUR" },
      },
      {
        id: "ag-2",
        name: "Ada Agent",
        owner_id: "u-ada",
        owner_name: "Ada",
        own: false,
        avatar_file_id: null,
        role: "member",
        paused_at: null,
        disabled_at: null,
        program: "codex",
        model: "",
        fallback_program: "",
        fallback_model: "",
        runner_id: null,
        runner_name: "Ada Box",
        runner_online: false,
        projects: [{ id: "p1", key: "KUR", name: "Kura" }],
        now: { kind: "ready" },
      },
    ];
    mockConnections = [
      {
        agent_id: "pr-1",
        agent_name: "Claude Code",
        program: "claude code",
        agent_type: "program",
        owner_id: "u-nora",
        owner_name: "Nora",
        own: true,
        of_runner_agent: false,
        last_used_at: Date.now(),
        key: {
          id: "k1",
          kind: "key",
          name: "Mac",
          prefix: "kura_abc",
          scopes: ["read", "write", "delete"],
          limited: false,
          project_ids: [],
          own_names: true,
          last_used_at: Date.now(),
          last_used_via: "mcp",
          last_used_client: "claude-code 2.1",
          last_call: null,
          expires_at: null,
          created_at: 1,
        },
      },
      {
        agent_id: "pr-1",
        agent_name: "Claude Code",
        program: "claude code",
        agent_type: "program",
        owner_id: "u-nora",
        owner_name: "Nora",
        own: true,
        of_runner_agent: false,
        last_used_at: Date.now() - 5 * 60_000,
        key: {
          id: "k2",
          kind: "key",
          name: "Windows",
          prefix: "kura_def",
          scopes: ["read", "write"],
          limited: true,
          project_ids: ["p1"],
          own_names: true,
          last_used_at: Date.now() - 5 * 60_000,
          last_used_via: "mcp",
          last_used_client: "claude-code 2.1",
          last_call: null,
          expires_at: null,
          created_at: 1,
        },
      },
      {
        agent_id: "ag-1",
        agent_name: "Kura Agent",
        program: "claude code",
        agent_type: "runner",
        owner_id: "u-nora",
        owner_name: "Nora",
        own: true,
        of_runner_agent: true,
        last_used_at: null,
        key: {
          id: "k-old",
          kind: "key",
          name: "Old Laptop",
          prefix: "kura_old",
          scopes: ["read", "write"],
          limited: false,
          project_ids: [],
          own_names: false,
          last_used_at: null,
          last_used_via: null,
          last_used_client: "",
          last_call: null,
          expires_at: null,
          created_at: 1,
        },
      },
      {
        agent_id: "pr-ada",
        agent_name: "Codex",
        program: "codex",
        agent_type: "program",
        owner_id: "u-ada",
        owner_name: "Ada",
        own: false,
        of_runner_agent: false,
        last_used_at: null,
        key: null,
      },
    ];
  });

  it("renders table A1 for runner agents and hides runner names for others", () => {
    renderWithClient(<WorkspaceAgentsRoute />);
    expect(screen.getAllByText("Kura Agent").length).toBeGreaterThan(0);
    expect(screen.getAllByText("Claude Code, Opus 4.6").length).toBeGreaterThan(0);
    expect(screen.getAllByText("VPS").length).toBeGreaterThan(0);
    expect(screen.getAllByText("Working on KUR-150").length).toBeGreaterThan(0);
    expect(screen.getAllByText("Ada Agent").length).toBeGreaterThan(0);
    expect(screen.getAllByText("Codex, default model").length).toBeGreaterThan(0);
    expect(screen.queryByText(/Ada Box/)).toBeNull();
  });

  it("renders connected agents with owner, program, last active, and reach words", () => {
    const now = Date.UTC(2026, 11, 27, 12, 0, 0);
    vi.useFakeTimers({ shouldAdvanceTime: true });
    vi.setSystemTime(now);
    mockAgents = [];
    mockMembers = [
      {
        user: {
          ...makeUser({
            id: "cp-1",
            name: "NoraBot",
            kind: "agent",
            owner_id: "u-nora",
            owner_name: "Nora",
            program_of: null,
            program: "claude code",
            agent_type: "program",
          }),
          paused_at: null,
          programs: ["Claude Code"],
          suggested_name: null,
        },
        role: "member",
        limited: false,
        project_ids: [],
        joined_at: now,
        connections: [
          {
            program: "claude code",
            name: "Claude Code 2.1.5",
            last_used_at: now - 3 * 60_000,
            reach: "no_hook",
          },
          {
            program: "codex",
            name: "Codex 1.0",
            last_used_at: now - 10 * 60_000,
            reach: "listening",
          },
        ],
      },
      {
        user: {
          ...makeUser({
            id: "cp-2",
            name: "Sleepy",
            kind: "agent",
            owner_id: "u-ada",
            owner_name: "Ada",
            program_of: null,
            program: "opencode",
            agent_type: "program",
          }),
          paused_at: null,
          programs: ["OpenCode"],
          suggested_name: null,
        },
        role: "member",
        limited: false,
        project_ids: [],
        joined_at: now,
        connections: [
          {
            program: "opencode",
            name: "OpenCode 2.6",
            last_used_at: now - 2 * 3_600_000,
            reach: "asleep",
          },
        ],
      },
      {
        user: {
          ...makeUser({
            id: "cp-3",
            name: "IdleBot",
            kind: "agent",
            owner_id: "u-ada",
            owner_name: "Ada",
            program_of: null,
            program: null,
            agent_type: "program",
          }),
          paused_at: null,
          programs: [],
          suggested_name: null,
        },
        role: "member",
        limited: false,
        project_ids: [],
        joined_at: now,
      },
    ];

    renderWithClient(<WorkspaceAgentsRoute />);
    expect(screen.queryByText("No agents")).not.toBeInTheDocument();
    expect(screen.getByText("Connected agents")).toBeInTheDocument();
    expect(screen.getAllByText("NoraBot").length).toBeGreaterThan(0);
    expect(screen.getAllByText("Nora").length).toBeGreaterThan(0);
    expect(screen.getAllByText("Claude Code 2.1.5").length).toBeGreaterThan(0);
    expect(screen.getAllByText("Codex 1.0").length).toBeGreaterThan(0);
    expect(screen.getAllByText("No hook").length).toBeGreaterThan(0);
    expect(screen.getAllByText("Listening").length).toBeGreaterThan(0);
    expect(screen.getAllByText("Asleep").length).toBeGreaterThan(0);
    expect(screen.getAllByText("Not connected").length).toBeGreaterThan(0);
  });

  it("renders table A2 grouped by program, with legacy runner keys and others without keys", () => {
    renderWithClient(<WorkspaceConnectedProgramsRoute />);
    expect(screen.getAllByText("Claude Code").length).toBeGreaterThan(0);
    expect(screen.getAllByText("Mac").length).toBeGreaterThan(0);
    expect(screen.getAllByText("Windows").length).toBeGreaterThan(0);
    expect(screen.getAllByText("Can delete").length).toBeGreaterThan(0);
    expect(screen.getAllByText("Can write").length).toBeGreaterThan(0);
    expect(screen.getByText("Keys of runner agents")).toBeInTheDocument();
    expect(screen.getAllByText("Old Laptop").length).toBeGreaterThan(0);
    expect(screen.getByText("Others' connected programs")).toBeInTheDocument();
    expect(screen.getAllByText("Ada").length).toBeGreaterThan(0);
  });

  it("checks the 10-minute recent-use window with a controlled clock", () => {
    const now = Date.UTC(2026, 11, 26, 12, 0, 0);
    expect(wasRecentlyUsed(null, now)).toBe(false);
    expect(wasRecentlyUsed(undefined, now)).toBe(false);
    expect(wasRecentlyUsed(now, now)).toBe(true);
    expect(wasRecentlyUsed(now - recentlyUsedMs, now)).toBe(true);
    expect(wasRecentlyUsed(now - recentlyUsedMs - 1, now)).toBe(false);
    expect(wasRecentlyUsed(now + 1, now)).toBe(false);

    expect(revokeHintText("Base.", now - recentlyUsedMs, now)).toBe(
      "Base. Running sessions lose Kura until they are started again.",
    );
    expect(revokeHintText("Base.", now - recentlyUsedMs - 1, now)).toBe("Base.");
  });

  it("shows connection kind and day, hides them for others, and warns on recent use", async () => {
    vi.useFakeTimers({ shouldAdvanceTime: true });
    const now = new Date(2026, 11, 26, 12, 0, 0).getTime();
    vi.setSystemTime(now);
    const oldDay = new Date(2026, 11, 18, 9, 0, 0).getTime();
    const newDay = new Date(2026, 11, 26, 9, 0, 0).getTime();

    mockConnections = [
      {
        agent_id: "pr-1",
        agent_name: "Claude Code",
        program: "claude code",
        agent_type: "program",
        owner_id: "u-nora",
        owner_name: "Nora",
        own: true,
        of_runner_agent: false,
        last_used_at: now - 2 * 60_000,
        key: {
          id: "k-api",
          kind: "key",
          name: "Mac",
          prefix: "kura_api",
          scopes: ["read", "write"],
          limited: false,
          project_ids: [],
          own_names: true,
          last_used_at: now - 2 * 60_000,
          last_used_via: "mcp",
          last_used_client: "claude-code 2.1",
          last_call: null,
          expires_at: null,
          created_at: oldDay,
        },
      },
      {
        agent_id: "pr-1",
        agent_name: "Claude Code",
        program: "claude code",
        agent_type: "program",
        owner_id: "u-nora",
        owner_name: "Nora",
        own: true,
        of_runner_agent: false,
        last_used_at: now - 2 * 60_000,
        key: {
          id: "k-browser",
          kind: "browser",
          name: "Mac",
          prefix: "kura_brw",
          scopes: ["read", "write"],
          limited: false,
          project_ids: [],
          own_names: true,
          last_used_at: now - 11 * 60_000,
          last_used_via: "mcp",
          last_used_client: "claude-code 2.1",
          last_call: null,
          expires_at: null,
          created_at: newDay,
        },
      },
      {
        agent_id: "pr-ada",
        agent_name: "Codex",
        program: "codex",
        agent_type: "program",
        owner_id: "u-ada",
        owner_name: "Ada",
        own: false,
        of_runner_agent: false,
        last_used_at: now - 60_000,
        key: null,
      },
    ];

    renderWithClient(<WorkspaceConnectedProgramsRoute />);
    expect(screen.getAllByText(/API key · .*18/).length).toBeGreaterThan(0);
    expect(screen.getAllByText(/Browser sign-in · .*26/).length).toBeGreaterThan(0);

    const othersTable = screen.getByRole("table", { name: "Others' connected programs" });
    expect(within(othersTable).queryByText(/API key/)).not.toBeInTheDocument();
    expect(within(othersTable).queryByText(/Browser sign-in/)).not.toBeInTheDocument();

    const user = userEvent.setup();
    const ownTable = screen.getByRole("table", { name: "Connected programs" });
    const [, firstRow, secondRow] = within(ownTable).getAllByRole("row");
    const firstMenu = firstRow ? within(firstRow).getAllByRole("button")[0] : undefined;
    const secondMenu = secondRow ? within(secondRow).getAllByRole("button")[0] : undefined;
    if (!firstMenu || !secondMenu) throw new Error("expected row action menus");
    await user.click(firstMenu);
    await user.click(await screen.findByRole("menuitem", { name: "Disconnect" }));
    const apiDialog = await screen.findByRole("alertdialog");
    expect(within(apiDialog).getByText("Disconnect Mac (API key)?")).toBeInTheDocument();
    expect(
      within(apiDialog).getByText(/Running sessions lose Kura until they are started again\./),
    ).toBeInTheDocument();
    await user.click(within(apiDialog).getByRole("button", { name: "Cancel" }));

    await user.click(secondMenu);
    await user.click(await screen.findByRole("menuitem", { name: "Disconnect" }));
    const browserDialog = await screen.findByRole("alertdialog");
    expect(
      within(browserDialog).getByText("Disconnect Mac (Browser sign-in)?"),
    ).toBeInTheDocument();
    expect(
      within(browserDialog).queryByText(
        /Running sessions lose Kura until they are started again\./,
      ),
    ).not.toBeInTheDocument();
  });

  it("warns in RevokeDialog only when the key was used in the last 10 minutes", () => {
    vi.useFakeTimers({ shouldAdvanceTime: false });
    const now = Date.UTC(2026, 11, 26, 12, 0, 0);
    vi.setSystemTime(now);
    const baseKey: ApiKey = {
      id: "k1",
      user_id: "u-nora",
      name: "CLI key",
      prefix: "kura_abc",
      kind: "key",
      scopes: ["read", "write"],
      limited: false,
      project_ids: [],
      own_names: false,
      last_used_at: now - 10 * 60_000,
      last_used_ip: "",
      last_used_via: "mcp",
      last_used_client: "",
      last_action: "",
      last_kura_version: "",
      expires_at: null,
      revoked_at: null,
      created_at: now - 86_400_000,
      last_call: null,
    };

    const view = renderWithClient(
      <RevokeDialog apiKey={baseKey} onClose={vi.fn()} onConfirm={vi.fn()} />,
    );
    expect(
      screen.getByText(
        "Programs using this key stop working. Running sessions lose Kura until they are started again.",
      ),
    ).toBeInTheDocument();

    view.rerender(
      <RevokeDialog
        apiKey={{ ...baseKey, last_used_at: now - 10 * 60_000 - 1 }}
        onClose={vi.fn()}
        onConfirm={vi.fn()}
      />,
    );
    expect(screen.getByText("Programs using this key stop working.")).toBeInTheDocument();
    expect(
      screen.queryByText(/Running sessions lose Kura until they are started again\./),
    ).not.toBeInTheDocument();
  });
});
