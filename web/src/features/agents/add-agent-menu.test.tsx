import { screen, waitFor } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { beforeEach, describe, expect, it, vi } from "vitest";
import type { Member, Runner, TeamNode } from "@/api/types";
import { setLocale } from "@/i18n";
import { renderWithClient } from "@/test/render";
import {
  AddAgentMenu,
  buildProgramOfferings,
  formatSettingsChangedMessage,
} from "./add-agent-menu";

const mockNavigate = vi.fn();
const mockQuickMutate = vi.fn();
const mockCreateNodeMutate = vi.fn();

vi.mock(import("@tanstack/react-router"), async (importOriginal) => {
  const actual = await importOriginal();
  return {
    ...actual,
    Link: (({
      children,
      to,
      ...rest
    }: {
      children?: React.ReactNode;
      to?: string;
    } & React.AnchorHTMLAttributes<HTMLAnchorElement>) => (
      <a href={to} {...rest}>
        {children}
      </a>
    )) as typeof actual.Link,
    useNavigate: (() => mockNavigate) as typeof actual.useNavigate,
  };
});

vi.mock("@/api/runners", () => ({
  useCreateQuickTeamAgent: () => ({ mutateAsync: mockQuickMutate, isPending: false }),
  useCreateTeamNode: () => ({ mutateAsync: mockCreateNodeMutate, isPending: false }),
}));

function makeRunner(overrides: Partial<Runner>): Runner {
  return {
    id: "r-vps",
    name: "VPS",
    version: "2.2.0",
    restart_due: false,
    platform: "linux/amd64",
    programs: {
      antigravity: {
        version: "1.0.0",
        signed_in: true,
        detail: "",
        models: [
          { id: "gemini-helium", label: "Gemini Helium", efforts: ["high"], default: true },
          { id: "gemini-neon", label: "Gemini Neon", efforts: ["high"] },
        ],
      },
      "claude code": {
        version: "1.0.0",
        signed_in: true,
        detail: "",
        models: [],
      },
      codex: {
        version: "1.0.0",
        signed_in: false,
        detail: "",
        models: [],
      },
    },
    max_jobs: 2,
    build_places: 1,
    build_ready: false,
    browser_ready: false,
    paused_at: null,
    quiet_hours: { enabled: false, days: [], from: "01:00", to: "08:00" },
    in_quiet_hours: false,
    disk_used_bytes: 0,
    disk_low: false,
    disk: {
      disk_limit_gb: null,
      worktree_days: null,
      build_disk_limit_gb: null,
      build_copy_hours: null,
      min_free_gb: null,
      defaults: {
        disk_limit_gb: 20,
        worktree_days: 7,
        build_disk_limit_gb: 20,
        build_copy_hours: 24,
        min_free_gb: 5,
      },
    },
    unpushed_worktrees: [],
    memory_bytes: 0,
    created_at: 1,
    last_seen_at: 1000,
    online: true,
    state: "online",
    running_jobs: 0,
    ...overrides,
  };
}

const dummyNode: TeamNode = {
  id: "n-1",
  project_id: "p-1",
  team_of: "u-nora",
  role: "Kura Orchestrator",
  purpose: "",
  duty: "auto",
  effective_duty: "works",
  has_children: false,
  agent_id: "a-top",
  agent_name: "Orchestrator",
  owner_id: "u-nora",
  parent_id: null,
  position: 0,
  program: null,
  model: null,
  effort: null,
  instructions: null,
  created_at: 10,
  updated_at: 500,
  effective_program: "antigravity",
  effective_model: "gemini-helium",
  effective_effort: "high",
  effective_instructions: "",
  has_setup: true,
  setup_enabled: true,
  has_runner: true,
  tokens_today: 0,
};

describe("buildProgramOfferings", () => {
  beforeEach(() => setLocale("en"));

  it("orders signed-in last-used first and signed-out last", () => {
    const offerings = buildProgramOfferings([makeRunner({})], [dummyNode], [], "u-nora");
    expect(offerings.map((o) => [o.program, o.signedIn])).toEqual([
      ["antigravity", true],
      ["claude code", true],
      ["codex", false],
    ]);
    expect(offerings.every((o) => !o.showRunnerName)).toBe(true);
  });

  it("starts with the model that this team used last", () => {
    const models = [
      { id: "gemini-helium", label: "Gemini Helium", default: true },
      { id: "gemini-neon", label: "Gemini Neon" },
    ];
    const runner = makeRunner({});
    runner.programs = { antigravity: { version: "1", signed_in: true, models } } as never;
    const model = (nodes: TeamNode[]) =>
      buildProgramOfferings([runner], nodes, [], "u-nora")[0]?.defaultModel?.id;
    expect(model([])).toBe("gemini-helium");
    expect(
      model([
        dummyNode,
        { ...dummyNode, id: "n-2", updated_at: 600, effective_model: "gemini-neon" },
      ]),
    ).toBe("gemini-neon");
    expect(model([{ ...dummyNode, effective_model: "gone" }])).toBe("gemini-helium");
  });

  it("shows runner name only when multiple runners differ", () => {
    const r1 = makeRunner({ id: "r-1", name: "VPS" });
    const r2Same = makeRunner({ id: "r-2", name: "Mac" });
    const same = buildProgramOfferings([r1, r2Same], [], [], "u-nora");
    expect(same.every((o) => !o.showRunnerName)).toBe(true);

    const r2Diff = makeRunner({
      id: "r-2",
      name: "Mac",
      programs: {
        codex: { version: "1.0.0", signed_in: true, detail: "", models: [] },
      },
    });
    const diff = buildProgramOfferings([r1, r2Diff], [], [], "u-nora");
    expect(diff.every((o) => o.showRunnerName)).toBe(true);
  });

  it("formats project settings message calmly", () => {
    expect(
      formatSettingsChangedMessage("Kura Orchestrator", [
        "agents_plans",
        "agents_side",
        "agents_reviewer_id",
      ]),
    ).toBe("Kura Orchestrator now answers questions, approves plans and reviews");
    expect(
      formatSettingsChangedMessage("Team lead", [
        "agents_plans",
        "agents_side",
        "agents_reviewer_id",
        "agents_merge",
        "agents_rights",
      ]),
    ).toBe(
      "Team lead now answers questions, approves plans, reviews and merges reviewed work automatically (Git rights: Full)",
    );
    expect(formatSettingsChangedMessage("Team lead", ["agents_merge"])).toBe(
      "Team lead now merges reviewed work automatically",
    );
    setLocale("tr");
    expect(
      formatSettingsChangedMessage("Takım lideri", [
        "agents_plans",
        "agents_side",
        "agents_reviewer_id",
        "agents_merge",
        "agents_rights",
      ]),
    ).toBe(
      "Takım lideri artık soruları yanıtlıyor, plan onaylıyor, review yapıyor ve review'dan geçen işleri otomatik merge ediyor (Git yetkisi: Tam yetki)",
    );
    setLocale("en");
  });
});

describe("AddAgentMenu interactions", () => {
  beforeEach(() => {
    setLocale("en");
    mockNavigate.mockReset();
    mockQuickMutate.mockReset();
    mockCreateNodeMutate.mockReset();
  });

  it("shows Connect a computer first when there is no runner", async () => {
    const user = userEvent.setup();
    renderWithClient(
      <AddAgentMenu
        workspaceSlug="ws"
        projectKey="PRJ"
        projectId="p-1"
        accountId="u-nora"
        runners={[]}
        nodes={[]}
        members={[]}
        onAdded={vi.fn()}
      >
        <button type="button">Add agent</button>
      </AddAgentMenu>,
    );
    await user.click(screen.getByRole("button", { name: "Add agent" }));
    const link = await screen.findByRole("menuitem", { name: "Connect a computer first" });
    expect(link).toHaveAttribute("href", "/settings/runners");
  });

  it("creates agent on click and ignores double click while pending", async () => {
    const user = userEvent.setup();
    let resolveCreate!: (val: unknown) => void;
    mockQuickMutate.mockImplementation(
      () =>
        new Promise((resolve) => {
          resolveCreate = resolve;
        }),
    );
    const onAdded = vi.fn();
    renderWithClient(
      <AddAgentMenu
        workspaceSlug="ws"
        projectKey="PRJ"
        projectId="p-1"
        accountId="u-nora"
        runners={[makeRunner({})]}
        nodes={[dummyNode]}
        members={[]}
        onAdded={onAdded}
      >
        <button type="button">Add agent</button>
      </AddAgentMenu>,
    );
    await user.click(screen.getByRole("button", { name: "Add agent" }));
    const rowBtn = await screen.findByRole("menuitem", { name: "Antigravity" });
    await user.click(rowBtn);
    await user.click(rowBtn);
    expect(mockQuickMutate).toHaveBeenCalledTimes(1);
    expect(mockQuickMutate).toHaveBeenCalledWith({
      program: "antigravity",
      model: "gemini-helium",
      name: "Gemini Helium",
    });

    resolveCreate({
      agent: { user: { id: "a-2" } },
      setup: { agent_id: "a-2" },
      node: { ...dummyNode, id: "n-2", agent_id: "a-2", role: "Coder" },
      project_changed: [],
    });
    await waitFor(() => expect(onAdded).toHaveBeenCalledTimes(1));
  });

  it("supports keyboard navigation into models, Escape back, and Sign in row", async () => {
    const user = userEvent.setup();
    const onAdded = vi.fn();
    mockQuickMutate.mockResolvedValue({
      agent: { user: { id: "a-2" } },
      setup: { agent_id: "a-2" },
      node: { ...dummyNode, id: "n-2", agent_id: "a-2", role: "Coder" },
      project_changed: [],
    });
    renderWithClient(
      <AddAgentMenu
        workspaceSlug="ws"
        projectKey="PRJ"
        projectId="p-1"
        accountId="u-nora"
        runners={[makeRunner({})]}
        nodes={[dummyNode]}
        members={[] as Member[]}
        onAdded={onAdded}
      >
        <button type="button">Add agent</button>
      </AddAgentMenu>,
    );
    await user.click(screen.getByRole("button", { name: "Add agent" }));
    const menu = await screen.findByRole("menu", { name: "Add agent" });
    menu.focus();

    // Right arrow opens models for Antigravity.
    await user.keyboard("{ArrowRight}");
    expect(await screen.findByRole("menuitem", { name: "Gemini Neon" })).toBeInTheDocument();

    // Escape goes one step back to main menu (keeps menu open).
    await user.keyboard("{Escape}");
    expect(await screen.findByRole("menuitem", { name: "Codex" })).toBeInTheDocument();

    // Right arrow again (starts on checked Gemini Helium), ArrowDown picks Gemini Neon, then Enter creates with Gemini Neon.
    await user.keyboard("{ArrowRight}{ArrowDown}{Enter}");
    expect(await screen.findByText("Gemini Neon")).toBeInTheDocument();
    await user.keyboard("{Enter}");
    await waitFor(() =>
      expect(mockQuickMutate).toHaveBeenCalledWith({
        program: "antigravity",
        model: "gemini-neon",
        name: "Gemini Neon",
      }),
    );

    // Sign in row routes to /settings/runners with signIn, runner and back.
    await user.click(screen.getByRole("button", { name: "Add agent" }));
    const codexRow = await screen.findByRole("menuitem", { name: "Codex" });
    await user.click(codexRow);
    expect(mockNavigate).toHaveBeenCalledWith({
      to: "/settings/runners",
      search: { signIn: "codex", runner: "r-vps", back: "/w/ws/p/PRJ/agents" },
    });
  });
});
