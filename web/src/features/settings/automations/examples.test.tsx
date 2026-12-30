import { act, screen, waitFor, within } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { afterEach, expect, it, vi } from "vitest";
import { keys } from "@/api/keys";
import type { Automation, Label, Member, ProjectDetail } from "@/api/types";
import { setLocale } from "@/i18n";
import {
  instance,
  makeAccount,
  makeProject,
  makeProjectDetail,
  makeUser,
  makeWorkspace,
} from "@/test/fixtures";
import { mockApi, problem } from "@/test/mock-api";
import { renderApp } from "@/test/render";
import { resolveAutomationExample, resolveAutomationExamples } from "./examples";

function mockWide(matches: boolean) {
  vi.stubGlobal("matchMedia", (query: string) => ({
    matches: query === "(min-width: 1024px)" ? matches : false,
    media: query,
    addEventListener: () => {},
    removeEventListener: () => {},
  }));
}

const bugType = {
  id: "type-bug",
  project_id: "project-1",
  name: "Bug",
  icon: "bug",
  level: "standard" as const,
  plan_first_at: null,
  rank: "b",
};

const triageLabel: Label = {
  id: "label-triage",
  workspace_id: "workspace-1",
  name: "triage",
  color: "amber",
};

const ownerMember: Member = {
  user: {
    ...makeUser({ id: "user-1", name: "Mira Stone" }),
    paused_at: null,
    programs: [],
    suggested_name: null,
  },
  role: "owner",
  limited: false,
  project_ids: [],
  joined_at: 1,
};

const runnerAgentMember: Member = {
  user: {
    ...makeUser({
      id: "agent-runner",
      name: "Builder",
      kind: "agent",
      agent_type: "runner",
      owner_id: "user-1",
      owner_name: "Mira Stone",
      email: null,
    }),
    paused_at: null,
    programs: [],
    suggested_name: null,
  },
  role: "member",
  limited: false,
  project_ids: [],
  joined_at: 1,
  runner: { state: "free" },
};

const otherOwnerMember: Member = {
  user: {
    ...makeUser({ id: "user-2", name: "Alex Park", email: "alex@example.com" }),
    paused_at: null,
    programs: [],
    suggested_name: null,
  },
  role: "member",
  limited: false,
  project_ids: [],
  joined_at: 1,
};

const otherRunnerAgentMember: Member = {
  user: {
    ...makeUser({
      id: "agent-other",
      name: "Alpha",
      kind: "agent",
      agent_type: "runner",
      owner_id: "user-2",
      owner_name: "Alex Park",
      email: null,
    }),
    paused_at: null,
    programs: [],
    suggested_name: null,
  },
  role: "member",
  limited: false,
  project_ids: [],
  joined_at: 1,
  runner: { state: "free" },
};

const programAgentMember: Member = {
  user: {
    ...makeUser({
      id: "agent-program",
      name: "Helper",
      kind: "agent",
      agent_type: "program",
      owner_id: "user-1",
      owner_name: "Mira Stone",
      email: null,
    }),
    paused_at: null,
    programs: [],
    suggested_name: null,
  },
  role: "member",
  limited: false,
  project_ids: [],
  joined_at: 1,
};

function projectWithBug(overrides: Partial<ProjectDetail> = {}): ProjectDetail {
  const base = makeProjectDetail();
  return makeProjectDetail({
    agents_run: true,
    types: [...base.types, bugType],
    ...overrides,
  });
}

function baseRoutes(overrides: Record<string, unknown> = {}, detail = projectWithBug()) {
  return {
    "GET /instance": instance,
    "GET /me": makeAccount(),
    "GET /me/notifications": { unread: 0, items: [] },
    "GET /workspaces": [makeWorkspace()],
    "GET /workspaces/workspace-1/projects": [makeProject({ access: detail.access })],
    "GET /projects/project-1": detail,
    "GET /workspaces/workspace-1/labels": [triageLabel],
    "GET /workspaces/workspace-1/members": [ownerMember, programAgentMember, runnerAgentMember],
    "GET /projects/project-1/sprints": [],
    "GET /projects/project-1/releases": [],
    "GET /projects/project-1/automations": [],
    ...overrides,
  };
}

afterEach(() => {
  setLocale("en");
  vi.unstubAllGlobals();
});

it("prefers an active runner agent that can write in the project and reports missing items accurately", () => {
  const detail = projectWithBug();
  const resolved = resolveAutomationExample("urgent-bug-agent", {
    project: detail,
    labels: [triageLabel],
    members: [ownerMember, programAgentMember, runnerAgentMember],
    meId: "user-1",
  });
  expect(resolved.missing).toEqual([]);
  expect(resolved.agentsOff).toBe(false);
  expect(resolved.draft.enabled).toBe(false);
  expect(resolved.draft.actions).toEqual([{ do: "start_agent", agent_id: "agent-runner" }]);
  expect(resolved.draft.condition).toEqual({ priority: "urgent", type_id: "type-bug" });

  // Another person's runner agent sorting first is ignored in favor of the signed-in person's own agent.
  const ownAfterOther = resolveAutomationExample("urgent-bug-agent", {
    project: detail,
    labels: [triageLabel],
    members: [ownerMember, otherOwnerMember, otherRunnerAgentMember, runnerAgentMember],
    meId: "user-1",
  });
  expect(ownAfterOther.missing).toEqual([]);
  expect(ownAfterOther.draft.actions).toEqual([{ do: "start_agent", agent_id: "agent-runner" }]);

  // Only another person's runner agent exists: do not offer it; report missing agent.
  const onlyOther = resolveAutomationExample("urgent-bug-agent", {
    project: detail,
    labels: [triageLabel],
    members: [ownerMember, otherOwnerMember, otherRunnerAgentMember],
    meId: "user-1",
  });
  expect(onlyOther.missing).toEqual(["agent"]);
  expect(onlyOther.draft.actions).toEqual([{ do: "start_agent", agent_id: "assignee" }]);

  // Only a program agent exists: report missing runner agent instead of picking it.
  const onlyProgram = resolveAutomationExample("urgent-bug-agent", {
    project: detail,
    labels: [triageLabel],
    members: [ownerMember, programAgentMember],
    meId: "user-1",
  });
  expect(onlyProgram.missing).toEqual(["agent"]);
  expect(onlyProgram.draft.actions).toEqual([{ do: "start_agent", agent_id: "assignee" }]);

  // Own runner agent without an attached enabled runner reports agentRunner.
  const unattachedRunner: Member = { ...runnerAgentMember, runner: undefined };
  const noRunnerAttached = resolveAutomationExample("urgent-bug-agent", {
    project: detail,
    labels: [triageLabel],
    members: [ownerMember, unattachedRunner],
    meId: "user-1",
  });
  expect(noRunnerAttached.missing).toEqual(["agentRunner"]);
  expect(noRunnerAttached.draft.actions).toEqual([{ do: "start_agent", agent_id: "assignee" }]);

  // Prefers free/working runner over paused runner.
  const pausedRunner: Member = {
    ...runnerAgentMember,
    user: { ...runnerAgentMember.user, id: "agent-paused", name: "AlphaPaused", paused_at: 5 },
    runner: { state: "paused" },
  };
  const prefersActive = resolveAutomationExample("urgent-bug-agent", {
    project: detail,
    labels: [triageLabel],
    members: [ownerMember, pausedRunner, runnerAgentMember],
    meId: "user-1",
  });
  expect(prefersActive.missing).toEqual([]);
  expect(prefersActive.draft.actions).toEqual([{ do: "start_agent", agent_id: "agent-runner" }]);

  // Disabled agents count as missing; agents_run off is reported alongside missing items.
  const disabledAgent: Member = {
    ...runnerAgentMember,
    user: { ...runnerAgentMember.user, disabled_at: 10 },
  };
  const noAgent = resolveAutomationExample("urgent-bug-agent", {
    project: makeProjectDetail(),
    labels: [],
    members: [ownerMember, disabledAgent],
    meId: "user-1",
  });
  expect(noAgent.missing).toEqual(["agent", "bugType"]);
  expect(noAgent.agentsOff).toBe(true);
  expect(noAgent.missingText).toBe(
    "Missing: a runner agent of yours, a Bug type. Running agents is turned off in this project.",
  );
  expect(noAgent.draft.actions).toEqual([{ do: "start_agent", agent_id: "assignee" }]);
  expect(noAgent.draft.condition).toEqual({ priority: "urgent" });

  // Active workspace agent excluded from a private project reports agentAccess.
  const privateNoAccess = resolveAutomationExample("urgent-bug-agent", {
    project: projectWithBug({ visibility: "private", members: [] }),
    labels: [],
    members: [ownerMember, runnerAgentMember],
    meId: "user-1",
  });
  expect(privateNoAccess.missing).toEqual(["agentAccess"]);

  // Workspace admin with project role viewer still has level 3 in levelSQL.
  const adminViewerOwner: Member = { ...ownerMember, role: "admin" };
  const adminWithViewerRole = resolveAutomationExample("urgent-bug-agent", {
    project: projectWithBug({ members: [{ user_id: "user-1", role: "viewer" }] }),
    labels: [triageLabel],
    members: [adminViewerOwner, runnerAgentMember],
    meId: "user-1",
  });
  expect(adminWithViewerRole.missing).toEqual([]);
  expect(adminWithViewerRole.draft.actions).toEqual([
    { do: "start_agent", agent_id: "agent-runner" },
  ]);

  // Viewer owner blocks the agent from writing.
  const viewerOwner: Member = { ...ownerMember, role: "viewer" };
  const blockedByOwner = resolveAutomationExample("urgent-bug-agent", {
    project: projectWithBug(),
    labels: [],
    members: [viewerOwner, runnerAgentMember],
    meId: "user-1",
  });
  expect(blockedByOwner.missing).toEqual(["agentAccess"]);

  // Missing owner in the member list counts as no access (levelSQL returns 0).
  const missingOwner = resolveAutomationExample("urgent-bug-agent", {
    project: projectWithBug(),
    labels: [],
    members: [runnerAgentMember],
    meId: "user-1",
  });
  expect(missingOwner.missing).toEqual(["agentAccess"]);
  expect(missingOwner.draft.actions).toEqual([{ do: "start_agent", agent_id: "assignee" }]);

  // agents_run turned off still prefills a usable own runner agent while warning.
  const agentsDisabled = resolveAutomationExample("urgent-bug-agent", {
    project: projectWithBug({ agents_run: false }),
    labels: [triageLabel],
    members: [ownerMember, runnerAgentMember],
    meId: "user-1",
  });
  expect(agentsDisabled.missing).toEqual([]);
  expect(agentsDisabled.agentsOff).toBe(true);
  expect(agentsDisabled.draft.actions).toEqual([{ do: "start_agent", agent_id: "agent-runner" }]);
  expect(agentsDisabled.missingText).toBe("Running agents is turned off in this project.");

  // Missing label and status are reported only once labels are loaded.
  const loadingLabels = resolveAutomationExamples({
    project: makeProjectDetail({ statuses: [] }),
    labels: undefined,
    members: undefined,
    meId: "user-1",
  });
  const statusExampleLoading = loadingLabels.find((e) => e.id === "status-add-label");
  expect(statusExampleLoading?.missing).toEqual(["status"]);
  const urgentExampleLoading = loadingLabels.find((e) => e.id === "urgent-bug-agent");
  expect(urgentExampleLoading?.missing).toEqual(["bugType"]);
  expect(urgentExampleLoading?.agentsOff).toBe(true);
  expect(urgentExampleLoading?.unresolvedAgent).toBe(true);

  const emptyLabels = resolveAutomationExample("status-add-label", {
    project: makeProjectDetail(),
    labels: [],
    members: [],
    meId: "user-1",
  });
  expect(emptyLabels.missing).toEqual(["label"]);
});

it("opens How it works in English and Turkish on the automations page", async () => {
  mockWide(true);
  mockApi(baseRoutes());
  const user = userEvent.setup();
  const first = renderApp("/settings/w/acme/p/WEB/automations");

  const trigger = await screen.findByRole("button", { name: "How it works" });
  await user.click(trigger);
  const aside = await screen.findByRole("complementary", { name: "How automations work" });
  expect(aside).toHaveTextContent("Automations run actions");
  first.unmount();

  setLocale("tr");
  mockApi(baseRoutes({ "GET /me": makeAccount({ locale: "tr" }) }));
  renderApp("/settings/w/acme/p/WEB/automations");
  const trTrigger = await screen.findByRole("button", { name: "Nasıl çalışır" });
  await user.click(trTrigger);
  const trAside = await screen.findByRole("complementary", { name: "Otomasyonlar nasıl çalışır" });
  expect(trAside).toHaveTextContent("Otomasyonlar bu projede");
});

it("shows four examples on the empty list and opens each prefilled and turned off without saving", async () => {
  const cases = [
    {
      id: "urgent-bug-agent",
      card: "Start an agent on urgent bugs",
      name: "Start agent on urgent bugs",
      check: () => {
        const form = document.getElementById("automation-rule-form") as HTMLElement;
        expect(within(form).getByText("Priority")).toBeInTheDocument();
        expect(within(form).getByText("Urgent")).toBeInTheDocument();
        expect(within(form).getByText("Bug")).toBeInTheDocument();
        expect(within(form).getByRole("combobox", { name: "Agent" })).toHaveTextContent(
          "Builder · Mira Stone",
        );
      },
    },
    {
      id: "overdue-notify-managers",
      card: "Tell managers about overdue issues",
      name: "Notify managers of overdue issues",
      check: () => {
        const form = document.getElementById("automation-rule-form") as HTMLElement;
        expect(within(form).getByLabelText("Message")).toHaveValue("{{key}} is overdue.");
        expect(within(form).getByRole("button", { name: "Project managers" })).toHaveAttribute(
          "aria-pressed",
          "true",
        );
      },
    },
    {
      id: "weekly-issue",
      card: "Create an issue every week",
      name: "Create a weekly issue",
      check: () => {
        const form = document.getElementById("automation-rule-form") as HTMLElement;
        expect(within(form).getByLabelText("Title")).toHaveValue("Weekly review ({{date}})");
        const timeGroup = within(form).getByRole("group", { name: "Time" });
        expect(within(timeGroup).getByRole("combobox", { name: "Hour" })).toHaveTextContent("09");
        expect(within(timeGroup).getByRole("combobox", { name: "Minute" })).toHaveTextContent("00");
        expect(within(form).getByText(/Every week/)).toBeInTheDocument();
      },
    },
    {
      id: "status-add-label",
      card: "Add a label when status changes",
      name: "Add label when status changes",
      check: () => {
        const form = document.getElementById("automation-rule-form") as HTMLElement;
        expect(within(form).getByRole("button", { name: "To: In Progress" })).toBeInTheDocument();
        expect(
          within(form).getByRole("button", { name: "Add labels: triage" }),
        ).toBeInTheDocument();
      },
    },
  ] as const;

  for (const example of cases) {
    const calls = mockApi(baseRoutes());
    const user = userEvent.setup();
    const { router, unmount } = renderApp("/settings/w/acme/p/WEB/automations");

    const link = await screen.findByRole("link", { name: new RegExp(example.card) });
    expect(link).toHaveAttribute(
      "href",
      `/settings/w/acme/p/WEB/automations/new?example=${example.id}`,
    );

    await user.click(link);
    await waitFor(() =>
      expect(router.state.location.pathname).toBe("/settings/w/acme/p/WEB/automations/new"),
    );

    expect(await screen.findByLabelText("Name")).toHaveValue(example.name);
    expect(screen.getByRole("switch", { name: "Enabled" })).toHaveAttribute(
      "aria-checked",
      "false",
    );
    example.check();
    expect(calls.some((c) => c.method === "POST")).toBe(false);

    // Leaving without edits does not ask to discard changes.
    await user.click(screen.getAllByRole("button", { name: "Cancel" })[0] as HTMLElement);
    await waitFor(() =>
      expect(router.state.location.pathname).toBe("/settings/w/acme/p/WEB/automations"),
    );
    expect(screen.queryByRole("dialog")).not.toBeInTheDocument();
    unmount();
  }
});

it("shows what is missing on example cards and inside the opened new automation form", async () => {
  mockApi(
    baseRoutes(
      {
        "GET /workspaces/workspace-1/labels": [],
        "GET /workspaces/workspace-1/members": [ownerMember],
      },
      makeProjectDetail(),
    ),
  );
  const user = userEvent.setup();
  renderApp("/settings/w/acme/p/WEB/automations");

  const agentCard = await screen.findByRole("link", { name: /Start an agent on urgent bugs/ });
  expect(
    within(agentCard).getByText(
      "Missing: a runner agent of yours, a Bug type. Running agents is turned off in this project.",
    ),
  ).toBeInTheDocument();

  const labelCard = screen.getByRole("link", { name: /Add a label when status changes/ });
  expect(within(labelCard).getByText("Missing: a label")).toBeInTheDocument();

  await user.click(agentCard);
  expect(
    await screen.findByText(
      "This example is missing: a runner agent of yours, a Bug type. Add it or adjust the fields before creating. Running agents is turned off in this project.",
    ),
  ).toBeInTheDocument();
  expect(screen.getByLabelText("Name")).toHaveValue("Start agent on urgent bugs");
  expect(screen.getByRole("switch", { name: "Enabled" })).toHaveAttribute("aria-checked", "false");
});

it("keeps missing-agent warning visible after members refetch until the form picks an agent", async () => {
  let members: Member[] = [ownerMember];
  mockApi(
    baseRoutes({
      "GET /workspaces/workspace-1/members": () => members,
    }),
  );
  const user = userEvent.setup();
  const { queryClient } = renderApp(
    "/settings/w/acme/p/WEB/automations/new?example=urgent-bug-agent",
  );

  expect(
    await screen.findByText(
      "This example is missing: a runner agent of yours. Add it or adjust the fields before creating.",
    ),
  ).toBeInTheDocument();

  // New agent data arriving after opening does not hide the warning while the form still says Assigned agent.
  members = [ownerMember, runnerAgentMember];
  await act(async () => {
    await queryClient.invalidateQueries({ queryKey: keys.members("workspace-1") });
  });
  await waitFor(() =>
    expect(queryClient.getQueryData<Member[]>(keys.members("workspace-1"))).toHaveLength(2),
  );
  expect(
    screen.getByText(
      "This example is missing: a runner agent of yours. Add it or adjust the fields before creating.",
    ),
  ).toBeInTheDocument();

  // Picking an agent in the form clears the notice.
  const form = document.getElementById("automation-rule-form") as HTMLElement;
  await user.click(within(form).getByRole("combobox", { name: "Agent" }));
  await user.click(await screen.findByRole("option", { name: "Builder · Mira Stone" }));
  expect(screen.queryByText(/This example is missing:/)).not.toBeInTheDocument();
});

it("shows agents-off notice on card and form when running agents is turned off", async () => {
  mockApi(baseRoutes({}, projectWithBug({ agents_run: false })));
  const user = userEvent.setup();
  renderApp("/settings/w/acme/p/WEB/automations");

  const agentCard = await screen.findByRole("link", { name: /Start an agent on urgent bugs/ });
  expect(
    within(agentCard).getByText("Running agents is turned off in this project."),
  ).toBeInTheDocument();

  await user.click(agentCard);
  expect(
    await screen.findByText(
      "Running agents is turned off in this project. Turn it on in agent settings before switching this automation on.",
    ),
  ).toBeInTheDocument();
  const form = document.getElementById("automation-rule-form") as HTMLElement;
  expect(within(form).getByRole("combobox", { name: "Agent" })).toHaveTextContent(
    "Builder · Mira Stone",
  );
});

it("keeps missing-label warning visible after labels arrive and shows warning when failed members load empty", async () => {
  let labels: Label[] = [];
  mockApi(
    baseRoutes({
      "GET /workspaces/workspace-1/labels": () => labels,
    }),
  );
  const { queryClient, unmount } = renderApp(
    "/settings/w/acme/p/WEB/automations/new?example=status-add-label",
  );

  expect(
    await screen.findByText(
      "This example is missing: a label. Add it or adjust the fields before creating.",
    ),
  ).toBeInTheDocument();

  labels = [triageLabel];
  await act(async () => {
    await queryClient.invalidateQueries({ queryKey: keys.labels("workspace-1") });
  });
  await waitFor(() =>
    expect(queryClient.getQueryData<Label[]>(keys.labels("workspace-1"))).toHaveLength(1),
  );
  expect(
    screen.getByText(
      "This example is missing: a label. Add it or adjust the fields before creating.",
    ),
  ).toBeInTheDocument();
  unmount();

  let failMembers = true;
  mockApi(
    baseRoutes({
      "GET /workspaces/workspace-1/members": () =>
        failMembers ? problem(500, "internal", "boom") : [ownerMember],
    }),
  );
  const retryView = renderApp("/settings/w/acme/p/WEB/automations/new?example=urgent-bug-agent");
  await screen.findByLabelText("Name");
  expect(screen.queryByText(/This example is missing:/)).not.toBeInTheDocument();

  failMembers = false;
  await act(async () => {
    await retryView.queryClient.invalidateQueries({ queryKey: keys.members("workspace-1") });
  });
  expect(
    await screen.findByText(
      "This example is missing: a runner agent of yours. Add it or adjust the fields before creating.",
    ),
  ).toBeInTheDocument();
});

it("does not report missing agent or label when those requests fail", async () => {
  mockApi(
    baseRoutes({
      "GET /workspaces/workspace-1/labels": problem(500, "internal", "boom"),
      "GET /workspaces/workspace-1/members": problem(500, "internal", "boom"),
    }),
  );
  renderApp("/settings/w/acme/p/WEB/automations");

  await screen.findByRole("link", { name: /Start an agent on urgent bugs/ });
  expect(screen.queryByText(/Missing:/)).not.toBeInTheDocument();
});

it("hides examples for read-only viewers and when automations already exist", async () => {
  mockApi(baseRoutes({}, projectWithBug({ access: "read" })));
  const readOnlyView = renderApp("/settings/w/acme/p/WEB/automations");
  expect(await screen.findByText("No automations yet")).toBeInTheDocument();
  expect(screen.queryByText("Start from an example")).not.toBeInTheDocument();
  expect(screen.getByRole("button", { name: "How it works" })).toBeInTheDocument();
  readOnlyView.unmount();

  const existing: Automation = {
    id: "rule-1",
    project_id: "project-1",
    name: "Existing rule",
    enabled: true,
    trigger: { on: "issue.created" },
    condition: {},
    actions: [{ do: "comment", text: "Hi" }],
    after_rules: false,
    max_per_hour: 60,
    runs_as: "user-1",
    runs_as_time_zone: null,
    created_by: "user-1",
    off_reason: null,
    failures: 0,
    next_run_at: null,
    last_run_at: null,
    revision: 1,
    created_at: 1,
    updated_at: 1,
  };
  mockApi(baseRoutes({ "GET /projects/project-1/automations": [existing] }));
  renderApp("/settings/w/acme/p/WEB/automations");
  expect(await screen.findByText("Existing rule")).toBeInTheDocument();
  expect(screen.queryByText("Start from an example")).not.toBeInTheDocument();
});

it("waits for workspace members before filling urgent-bug-agent on a direct URL load", async () => {
  let resolveMembers!: (value: Member[]) => void;
  const membersPromise = new Promise<Member[]>((resolve) => {
    resolveMembers = resolve;
  });
  mockApi(
    baseRoutes({
      "GET /workspaces/workspace-1/members": () => membersPromise,
    }),
  );

  renderApp("/settings/w/acme/p/WEB/automations/new?example=urgent-bug-agent");
  await waitFor(() => expect(screen.queryByLabelText("Name")).not.toBeInTheDocument());

  resolveMembers([ownerMember, runnerAgentMember]);
  expect(await screen.findByLabelText("Name")).toHaveValue("Start agent on urgent bugs");
  const form = document.getElementById("automation-rule-form") as HTMLElement;
  expect(within(form).getByRole("combobox", { name: "Agent" })).toHaveTextContent(
    "Builder · Mira Stone",
  );
});
