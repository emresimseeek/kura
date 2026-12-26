import { QueryClientProvider } from "@tanstack/react-query";
import { act, fireEvent, screen } from "@testing-library/react";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import type { Member, ProjectTalk, ProjectTeamSummary, TeamNode } from "@/api/types";
import { TooltipProvider } from "@/components/ui/tooltip";
import { setLocale } from "@/i18n";
import { renderWithClient } from "@/test/render";
import { panelWidthStore } from "../layout";
import ProjectAgentsPageRoute from "./agents";

let mockSearch: Record<string, unknown> = {};
let mockTeams: ProjectTeamSummary[] = [];
let mockNodes: TeamNode[] = [];
let mockTalks: ProjectTalk[] = [];
let mockContainerWidth = 1186;
const mockNavigate = vi.fn();
let resizeCallbacks: ResizeObserverCallback[] = [];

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
const noraHelper = {
  id: "a-helper",
  name: "HelperBot",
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

function makeNode(
  id: string,
  teamOf: string,
  agent: typeof noraBot,
  role: string,
  parentId: string | null = null,
  position = 0,
): TeamNode {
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
    parent_id: parentId,
    position,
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

class MockResizeObserver {
  callback: ResizeObserverCallback;
  constructor(callback: ResizeObserverCallback) {
    this.callback = callback;
    resizeCallbacks.push(callback);
  }
  observe() {}
  unobserve() {}
  disconnect() {
    resizeCallbacks = resizeCallbacks.filter((cb) => cb !== this.callback);
  }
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
      { user: noraHelper, role: "member" },
      { user: adaBot, role: "member" },
    ] as unknown as Member[],
  }),
}));

vi.mock("@/api/runners", () => ({
  useRunners: () => ({ isPending: false, data: [] }),
  useProjectTeams: () => ({ data: mockTeams, isPending: false }),
  useProjectTeam: () => ({ data: mockNodes, isPending: false, isError: false, refetch: vi.fn() }),
  useProjectTalks: () => ({ data: mockTalks, isPending: false }),
  useProjectProposals: () => ({ data: [], isPending: false }),
  useDeleteTeamNode: () => ({ mutateAsync: vi.fn(), isPending: false }),
  useTalkMessages: () => ({
    data: { pages: [[]] },
    isPending: false,
    isError: false,
    hasNextPage: false,
  }),
  usePostTalkMessage: () => ({ mutateAsync: vi.fn(), isPending: false, error: null }),
  useMarkTalkRead: () => ({ mutate: vi.fn(), isPending: false }),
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
  useAgentBrain: () => ({ data: undefined, isPending: false, isError: false }),
  useBrainChanges: () => ({ data: [], isPending: false, isError: false }),
  useBrainNote: () => ({ data: undefined, isPending: false, isError: false }),
  useAcceptBrainChange: () => ({ mutate: vi.fn(), isPending: false }),
  useRejectBrainChange: () => ({ mutate: vi.fn(), isPending: false }),
  useUndoBrainChange: () => ({ mutate: vi.fn(), isPending: false }),
  usePinBrainRule: () => ({ mutate: vi.fn(), isPending: false }),
  useUnpinBrainRule: () => ({ mutate: vi.fn(), isPending: false }),
  useSetBrainCore: () => ({ mutateAsync: vi.fn(), isPending: false }),
  useCreateBrainNote: () => ({ mutateAsync: vi.fn(), isPending: false }),
  useUpdateBrainNote: () => ({ mutateAsync: vi.fn(), isPending: false }),
  useDeleteBrainNote: () => ({ mutateAsync: vi.fn(), isPending: false }),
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

describe("ProjectAgentsPageRoute side-by-side chat", () => {
  const originalResizeObserver = globalThis.ResizeObserver;
  const originalGetBoundingClientRect = Element.prototype.getBoundingClientRect;

  beforeEach(() => {
    setLocale("en");
    panelWidthStore.remove();
    mockSearch = {};
    mockTalks = [];
    mockContainerWidth = 1186;
    mockNavigate.mockReset();
    resizeCallbacks = [];
    window.history.replaceState(null, "", "/w/ws/p/PRJ/agents");
    globalThis.ResizeObserver = MockResizeObserver as unknown as typeof ResizeObserver;
    Element.prototype.getBoundingClientRect = () =>
      ({
        width: mockContainerWidth,
        height: 800,
        top: 0,
        left: 0,
        right: mockContainerWidth,
        bottom: 800,
        x: 0,
        y: 0,
        toJSON: () => ({}),
      }) as DOMRect;
  });

  afterEach(() => {
    globalThis.ResizeObserver = originalResizeObserver;
    Element.prototype.getBoundingClientRect = originalGetBoundingClientRect;
  });

  const fireResize = (width: number) => {
    mockContainerWidth = width;
    act(() => {
      for (const cb of [...resizeCallbacks]) {
        cb([], {} as ResizeObserver);
      }
    });
  };

  it("hides the team selector when only the own team exists and names the first tab Chat", () => {
    mockTeams = [{ user_id: "u-nora", name: "Nora", agent_count: 1, working: 0 }];
    mockNodes = [makeNode("n-1", "u-nora", noraBot, "Lead")];
    renderWithClient(<ProjectAgentsPageRoute />);
    expect(screen.queryByRole("combobox", { name: "Team" })).not.toBeInTheDocument();
    expect(screen.getAllByRole("button", { name: "Add agent" }).length).toBeGreaterThan(0);
    expect(screen.getByRole("tab", { name: "Chat" })).toHaveAttribute("aria-selected", "true");
    expect(screen.queryByRole("tab", { name: "Talk" })).not.toBeInTheDocument();
    expect(screen.getByRole("tabpanel")).toBeInTheDocument();
  });

  it("keeps the tab when switching agents", () => {
    mockSearch = { agent: "a-nora", tab: "runs" };
    mockTeams = [{ user_id: "u-nora", name: "Nora", agent_count: 2, working: 0 }];
    mockNodes = [
      makeNode("n-1", "u-nora", noraBot, "Lead"),
      makeNode("n-2", "u-nora", noraHelper, "Helper", "n-1", 0),
    ];
    renderWithClient(<ProjectAgentsPageRoute />);
    fireEvent.click(screen.getByRole("button", { name: /Helper/ }));
    expect(mockNavigate).toHaveBeenCalledWith(
      expect.objectContaining({
        search: expect.objectContaining({ agent: "a-helper", tab: "runs" }),
        replace: true,
      }),
    );
  });

  it("resizes and persists the panel width with divider keyboard controls", () => {
    mockTeams = [{ user_id: "u-nora", name: "Nora", agent_count: 1, working: 0 }];
    mockNodes = [makeNode("n-1", "u-nora", noraBot, "Lead")];
    renderWithClient(<ProjectAgentsPageRoute />);
    const divider = screen.getByRole("separator", { name: "Agent panel width" });
    expect(divider).toHaveAttribute("aria-valuenow", "451");
    expect(divider).toHaveAttribute("aria-valuemin", "380");
    expect(divider).toHaveAttribute("aria-valuemax", "711");

    // On a right-hand panel, ArrowLeft widens it and ArrowRight narrows it.
    fireEvent.keyDown(divider, { key: "ArrowLeft" });
    expect(panelWidthStore.get()).toBe(467);
    expect(divider).toHaveAttribute("aria-valuenow", "467");

    fireEvent.keyDown(divider, { key: "ArrowRight" });
    expect(panelWidthStore.get()).toBe(451);

    fireEvent.keyDown(divider, { key: "Home" });
    expect(panelWidthStore.get()).toBe(380);

    fireEvent.keyDown(divider, { key: "End" });
    expect(panelWidthStore.get()).toBe(711);
  });

  it("switches between tree and list without flickering at the border", () => {
    const noraSecond = { ...noraHelper, id: "a-second", name: "SecondBot" };
    mockTeams = [{ user_id: "u-nora", name: "Nora", agent_count: 3, working: 0 }];
    mockNodes = [
      makeNode("n-1", "u-nora", noraBot, "Lead"),
      makeNode("n-2", "u-nora", noraHelper, "Helper", "n-1", 0),
      makeNode("n-3", "u-nora", noraSecond, "Second", "n-1", 1),
    ];
    // Tree width for 1 + 2 is 2 * 248 + 16 + 2 * 16 = 544 px.
    // With stored panel 450 (within 60% limit), left = container - 450.
    panelWidthStore.set(450);
    mockContainerWidth = 1002;
    renderWithClient(<ProjectAgentsPageRoute />);
    expect(screen.getByRole("application", { name: "Team canvas" })).toBeInTheDocument();

    // Dropping left to 543 switches to list.
    fireResize(993);
    expect(screen.queryByRole("application", { name: "Team canvas" })).not.toBeInTheDocument();
    expect(screen.getByRole("complementary")).toBeInTheDocument();

    // Returning to 544 and 567 stays list (deadband of 24 px).
    fireResize(994);
    expect(screen.queryByRole("application", { name: "Team canvas" })).not.toBeInTheDocument();
    fireResize(1017);
    expect(screen.queryByRole("application", { name: "Team canvas" })).not.toBeInTheDocument();

    // Reaching 568 (544 + 24) switches back to tree.
    fireResize(1018);
    expect(screen.getByRole("application", { name: "Team canvas" })).toBeInTheDocument();
  });

  it("strips legacy view query parameter from old links", () => {
    window.history.replaceState(null, "", "/w/ws/p/PRJ/agents?view=canvas&agent=a-nora&tab=brain");
    mockSearch = { agent: "a-nora", tab: "brain" };
    mockTeams = [{ user_id: "u-nora", name: "Nora", agent_count: 1, working: 0 }];
    mockNodes = [makeNode("n-1", "u-nora", noraBot, "Lead")];
    renderWithClient(<ProjectAgentsPageRoute />);
    expect(mockNavigate).toHaveBeenCalledWith(
      expect.objectContaining({
        search: expect.objectContaining({ agent: "a-nora", tab: "brain" }),
        replace: true,
      }),
    );
    const call = mockNavigate.mock.calls[0]?.[0];
    expect(call?.search).not.toHaveProperty("view");
  });

  it("shows list first on phone, pushes history on open, and returns to list on back", () => {
    mockContainerWidth = 390;
    mockTeams = [{ user_id: "u-nora", name: "Nora", agent_count: 1, working: 0 }];
    mockNodes = [makeNode("n-1", "u-nora", noraBot, "Lead")];
    const { rerender, queryClient } = renderWithClient(<ProjectAgentsPageRoute />);

    // List only, no divider or panel.
    expect(screen.queryByRole("separator", { name: "Agent panel width" })).not.toBeInTheDocument();
    expect(screen.queryByRole("button", { name: "Back to agents" })).not.toBeInTheDocument();

    // Tapping an agent pushes a history entry so browser Back returns to the list.
    fireEvent.click(screen.getByRole("button", { name: /Lead/ }));
    expect(mockNavigate).toHaveBeenCalledWith(
      expect.objectContaining({
        search: expect.objectContaining({ agent: "a-nora", tab: "talk" }),
        replace: false,
      }),
    );

    const backSpy = vi.spyOn(window.history, "back").mockImplementation(() => {});
    mockSearch = { agent: "a-nora", tab: "talk" };
    rerender(
      <QueryClientProvider client={queryClient}>
        <TooltipProvider>
          <ProjectAgentsPageRoute />
        </TooltipProvider>
      </QueryClientProvider>,
    );
    fireEvent.click(screen.getByRole("button", { name: "Back to agents" }));
    expect(backSpy).toHaveBeenCalledTimes(1);
    backSpy.mockRestore();
  });

  it("shows another person's team as Runs only without composer and lets a manager remove", () => {
    mockSearch = { of: "u-ada", agent: "a-ada" };
    mockTeams = [
      { user_id: "u-nora", name: "Nora", agent_count: 1, working: 0 },
      { user_id: "u-ada", name: "Ada", agent_count: 1, working: 0 },
    ];
    mockNodes = [makeNode("n-2", "u-ada", adaBot, "AdaLead")];
    renderWithClient(<ProjectAgentsPageRoute />);
    expect(screen.getByRole("combobox", { name: "Team" })).toBeInTheDocument();
    expect(screen.queryByRole("button", { name: "Add agent" })).not.toBeInTheDocument();
    expect(screen.queryByRole("tab", { name: "Chat" })).not.toBeInTheDocument();
    expect(screen.queryByRole("tab", { name: "Settings" })).not.toBeInTheDocument();
    expect(screen.queryByRole("tab", { name: "Brain" })).not.toBeInTheDocument();
    expect(screen.queryByRole("button", { name: "Send message" })).not.toBeInTheDocument();
    expect(screen.getByRole("button", { name: "Actions for AdaLead" })).toBeInTheDocument();
    expect(screen.getByText("No runs yet for AdaLead.")).toBeInTheDocument();
  });

  it("shows unread indicator on the chat tab and team list and opens a standalone chat", () => {
    mockTeams = [{ user_id: "u-nora", name: "Nora", agent_count: 1, working: 0 }];
    mockNodes = [makeNode("n-1", "u-nora", noraBot, "Lead")];
    mockTalks = [
      {
        id: "t-1",
        project_id: "p-1",
        agent_id: "a-nora",
        agent_name: "LeadBot",
        unread: true,
        open_questions: 1,
        has_setup: true,
        created_at: 1,
        updated_at: 2,
        job: null,
        waiting_for: [],
      },
      {
        id: "t-solo",
        project_id: "p-1",
        agent_id: "a-solo",
        agent_name: "SoloBot",
        unread: true,
        open_questions: 1,
        has_setup: false,
        created_at: 1,
        updated_at: 3,
        job: null,
        waiting_for: [],
      },
      {
        id: "t-old",
        project_id: "p-1",
        agent_id: "a-old",
        agent_name: "OldBot",
        unread: false,
        open_questions: 0,
        has_setup: true,
        created_at: 1,
        updated_at: 1,
        job: null,
        waiting_for: [],
      },
    ];
    mockSearch = { agent: "a-nora", tab: "runs" };
    const { container, rerender, queryClient } = renderWithClient(<ProjectAgentsPageRoute />);
    expect(container.querySelectorAll("[data-talk-unread]").length).toBeGreaterThanOrEqual(2);
    expect(
      screen.getByRole("tab", { name: /Chat/ }).querySelector("[data-talk-unread]"),
    ).not.toBeNull();
    // Outside-team chat with an open question is shown; old one without open questions stays hidden.
    expect(screen.getByRole("button", { name: /SoloBot/ })).toBeInTheDocument();
    expect(screen.queryByRole("button", { name: /OldBot/ })).not.toBeInTheDocument();

    // Opening a standalone agent chat without setup hides the composer.
    mockNodes = [];
    mockSearch = { agent: "a-solo", tab: "talk" };
    rerender(
      <QueryClientProvider client={queryClient}>
        <TooltipProvider>
          <ProjectAgentsPageRoute />
        </TooltipProvider>
      </QueryClientProvider>,
    );
    expect(screen.getByText("SoloBot", { selector: "span" })).toBeInTheDocument();
    expect(screen.queryByRole("tab", { name: "Settings" })).not.toBeInTheDocument();
    expect(screen.queryByPlaceholderText("Write to SoloBot…")).not.toBeInTheDocument();

    // Naming an old outside-team chat with a setup in the URL shows it and keeps the composer.
    mockSearch = { agent: "a-old", tab: "talk" };
    rerender(
      <QueryClientProvider client={queryClient}>
        <TooltipProvider>
          <ProjectAgentsPageRoute />
        </TooltipProvider>
      </QueryClientProvider>,
    );
    expect(screen.getByText("OldBot", { selector: "span" })).toBeInTheDocument();
    expect(screen.getByPlaceholderText("Write to OldBot…")).toBeInTheDocument();
  });
});
