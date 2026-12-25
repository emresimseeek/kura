import { screen } from "@testing-library/react";
import { beforeEach, describe, expect, it, vi } from "vitest";
import type { Member, ProjectTeamSummary, TeamNode } from "@/api/types";
import { setLocale } from "@/i18n";
import { renderWithClient } from "@/test/render";
import ProjectAgentsPageRoute from "./agents";

let mockSearch: Record<string, unknown> = {};
let mockTeams: ProjectTeamSummary[] = [];
let mockNodes: TeamNode[] = [];
const mockNavigate = vi.fn();

const noraUser = { id: "u-nora", name: "Nora", email: "nora@example.com", kind: "human" as const };
const adaUser = { id: "u-ada", name: "Ada", email: "ada@example.com", kind: "human" as const };
const noraBot = {
  id: "a-nora",
  name: "LeadBot",
  kind: "agent" as const,
  agent_type: "runner" as const,
  owner_id: "u-nora",
  paused_at: null,
};
const adaBot = {
  id: "a-ada",
  name: "AdaBot",
  kind: "agent" as const,
  agent_type: "runner" as const,
  owner_id: "u-ada",
  paused_at: null,
};

function makeNode(id: string, teamOf: string, agent: typeof noraBot, role: string): TeamNode {
  return {
    id,
    project_id: "p-1",
    team_of: teamOf,
    role,
    purpose: "",
    duty: "auto",
    effective_duty: "works",
    has_children: false,
    agent_id: agent.id,
    agent_name: agent.name,
    owner_id: teamOf,
    parent_id: null,
    position: 0,
    program: null,
    model: null,
    effort: null,
    instructions: null,
    created_at: 1,
    updated_at: 1,
    effective_program: "codex",
    effective_model: "",
    effective_effort: "",
    effective_instructions: "",
    has_setup: true,
    setup_enabled: true,
    has_runner: true,
    tokens_today: 0,
  };
}

vi.mock(import("@tanstack/react-router"), async (importOriginal) => {
  const actual = await importOriginal();
  return {
    ...actual,
    Link: (({ children }: { children?: React.ReactNode }) => (
      <span>{children}</span>
    )) as typeof actual.Link,
    useNavigate: (() => mockNavigate) as typeof actual.useNavigate,
    useSearch: (() => mockSearch) as typeof actual.useSearch,
  };
});

vi.mock("@/api/account", () => ({
  useAccount: () => noraUser,
}));

vi.mock("@/api/issues", () => ({
  useIssues: () => ({ data: { items: [] } }),
}));

vi.mock("@/api/members", () => ({
  useMembers: () => ({
    isPending: false,
    data: [
      { user: noraUser, role: "admin" },
      { user: adaUser, role: "member" },
      { user: noraBot, role: "member" },
      { user: adaBot, role: "member" },
    ] as unknown as Member[],
  }),
}));

vi.mock("@/api/runners", () => ({
  useRunners: () => ({ isPending: false, data: [] }),
  useProjectTeams: () => ({ data: mockTeams, isPending: false }),
  useProjectTeam: () => ({ data: mockNodes, isPending: false, isError: false, refetch: vi.fn() }),
  useProjectTalks: () => ({ data: [], isPending: false }),
  useProjectProposals: () => ({ data: [], isPending: false }),
  useDeleteTeamNode: () => ({ mutateAsync: vi.fn(), isPending: false }),
  useTalkMessages: () => ({
    data: { pages: [[]] },
    isPending: false,
    isError: false,
    hasNextPage: false,
  }),
  usePostTalkMessage: () => ({ mutateAsync: vi.fn(), isPending: false, error: null }),
  useMessageJob: () => ({ mutateAsync: vi.fn(), isPending: false, error: null }),
  useStopJob: () => ({ mutate: vi.fn(), isPending: false }),
  useTalkJobs: () => ({ data: [], isLoading: false }),
  useJob: () => ({ data: undefined, isLoading: false, isError: false }),
  useProjectBuilds: () => ({ data: [] }),
  useOrderProjectBuilds: () => ({ mutate: vi.fn() }),
  useRetryJob: () => ({ mutate: vi.fn(), mutateAsync: vi.fn(), isPending: false }),
  useAgentJobs: () => ({ data: { pages: [{ jobs: [] }] }, isLoading: false }),
  useProjectJobs: () => ({ data: { pages: [{ jobs: [] }] }, isLoading: false }),
  useUpdateTeamNode: () => ({ mutate: vi.fn() }),
  useCreateTeamNode: () => ({ mutateAsync: vi.fn(), isPending: false, error: null }),
  useCreateQuickTeamAgent: () => ({ mutateAsync: vi.fn(), isPending: false, error: null }),
  useAttachWorkspaceFile: () => vi.fn(),
  useJobSteps: () => ({ data: [], isLoading: false, isError: false }),
  useJobSummary: () => ({ data: undefined, isLoading: false, isError: false }),
}));

vi.mock("@/features/shell", () => ({
  TopBar: ({
    title,
    beside,
    actions,
  }: {
    title: string;
    beside?: React.ReactNode;
    actions?: React.ReactNode;
  }) => (
    <header>
      <h1>{title}</h1>
      {beside}
      {actions}
    </header>
  ),
  useWorkspace: () => ({ id: "w-1", slug: "ws" }),
  useProject: () => ({
    id: "p-1",
    key: "PRJ",
    name: "Project",
    access: "manage",
    archived_at: null,
  }),
}));

describe("ProjectAgentsPageRoute personal teams", () => {
  beforeEach(() => {
    setLocale("en");
    mockSearch = {};
    mockNavigate.mockReset();
  });

  it("hides the team selector when only the own team exists", () => {
    mockTeams = [{ user_id: "u-nora", name: "Nora", agent_count: 1, working: 0 }];
    mockNodes = [makeNode("n-1", "u-nora", noraBot, "Lead")];
    renderWithClient(<ProjectAgentsPageRoute />);
    expect(screen.queryByRole("combobox", { name: "Team" })).not.toBeInTheDocument();
    expect(screen.getAllByRole("button", { name: "Add agent" }).length).toBeGreaterThan(0);
  });

  it("shows the selector when another person has a team and keeps it read-only", () => {
    mockSearch = { of: "u-ada", view: "list", agent: "a-ada" };
    mockTeams = [
      { user_id: "u-nora", name: "Nora", agent_count: 1, working: 0 },
      { user_id: "u-ada", name: "Ada", agent_count: 1, working: 0 },
    ];
    mockNodes = [makeNode("n-2", "u-ada", adaBot, "AdaLead")];
    renderWithClient(<ProjectAgentsPageRoute />);
    expect(screen.getByRole("combobox", { name: "Team" })).toBeInTheDocument();
    expect(screen.queryByRole("button", { name: "Add agent" })).not.toBeInTheDocument();
    expect(screen.queryByRole("button", { name: "Talk" })).not.toBeInTheDocument();
    expect(screen.queryByRole("button", { name: "Settings" })).not.toBeInTheDocument();
    expect(screen.queryByRole("button", { name: "Brain" })).not.toBeInTheDocument();
    expect(screen.getByText("No runs yet for AdaLead.")).toBeInTheDocument();
  });
});
