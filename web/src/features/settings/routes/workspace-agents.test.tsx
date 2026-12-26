import { screen } from "@testing-library/react";
import { beforeEach, describe, expect, it, vi } from "vitest";
import type { Connection, Member } from "@/api/types";
import { setLocale } from "@/i18n";
import { makeUser } from "@/test/fixtures";
import { renderWithClient } from "@/test/render";
import WorkspaceConnectedProgramsRoute from "./workspace-connected-programs";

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

describe("Workspace Connected programs", () => {
  beforeEach(() => {
    setLocale("en");
    mockMembers = [];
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
});
