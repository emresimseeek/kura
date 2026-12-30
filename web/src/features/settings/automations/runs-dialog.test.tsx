import { QueryClientProvider } from "@tanstack/react-query";
import {
  createMemoryHistory,
  createRootRoute,
  createRoute,
  createRouter,
  Outlet,
  RouterProvider,
} from "@tanstack/react-router";
import { render, screen, waitFor } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { afterEach, expect, it, vi } from "vitest";
import { createQueryClient } from "@/api/query-client";
import type { Automation, AutomationRun } from "@/api/types";
import { TooltipProvider } from "@/components/ui/tooltip";
import { ProjectContext, WorkspaceContext } from "@/features/shell/scope";
import { loadLocale, setLocale } from "@/i18n";
import { formatDateTime } from "@/lib/format";
import { makeProjectDetail, makeUser, makeWorkspace } from "@/test/fixtures";
import { type ApiCall, mockApi } from "@/test/mock-api";
import { renderWithClient } from "@/test/render";
import { RunsDialog } from "./runs-dialog";

afterEach(() => {
  setLocale("en");
  vi.restoreAllMocks();
});

function mockBrowserZone(zone: string) {
  const Real = Intl.DateTimeFormat;
  function FakeDateTimeFormat(
    locales?: Intl.LocalesArgument,
    options?: Intl.DateTimeFormatOptions,
  ) {
    return new Real(locales, options?.timeZone ? options : { ...options, timeZone: zone });
  }
  return vi
    .spyOn(Intl, "DateTimeFormat")
    .mockImplementation(FakeDateTimeFormat as unknown as typeof Intl.DateTimeFormat);
}

const automation: Automation = {
  id: "rule-1",
  project_id: "project-1",
  name: "Chain rule",
  enabled: true,
  trigger: { on: "issue.created" },
  condition: {},
  actions: [{ do: "comment", text: "Hello" }],
  after_rules: true,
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

function makeRun(id: string, depth: number, overrides: Partial<AutomationRun> = {}): AutomationRun {
  return {
    id,
    automation_id: automation.id,
    issue_id: null,
    state: "done",
    reason: "",
    steps: [],
    on: "issue.created",
    actor_id: null,
    depth,
    created_at: 1_700_000_000_000,
    ended_at: 1_700_000_000_000,
    ...overrides,
  };
}

function renderRunsDialogWithContext(onClose = () => {}, ruleOverride: Automation = automation) {
  const queryClient = createQueryClient();
  queryClient.setDefaultOptions({ queries: { retry: false } });
  const workspace = makeWorkspace();
  const project = makeProjectDetail({
    fields: [
      {
        id: "cf-1",
        project_id: "project-1",
        name: "Severity",
        type: "select",
        options: ["Low", "High"],
        hidden_options: [],
        default_value: null,
        required: false,
        rank: "a",
      },
    ],
  });
  const rootRoute = createRootRoute({ component: () => <Outlet /> });
  const indexRoute = createRoute({
    getParentRoute: () => rootRoute,
    path: "/",
    component: () => (
      <WorkspaceContext value={workspace}>
        <ProjectContext value={project}>
          <RunsDialog automation={ruleOverride} onClose={onClose} />
        </ProjectContext>
      </WorkspaceContext>
    ),
  });
  const automationRoute = createRoute({
    getParentRoute: () => rootRoute,
    path: "/settings/w/$slug/p/$projectKey/automations/$automationId",
    component: () => <div>Automation page</div>,
  });
  const router = createRouter({
    routeTree: rootRoute.addChildren([indexRoute, automationRoute]),
    history: createMemoryHistory({ initialEntries: ["/"] }),
  });
  const view = render(
    <QueryClientProvider client={queryClient}>
      <TooltipProvider>
        <RouterProvider router={router} />
      </TooltipProvider>
    </QueryClientProvider>,
  );
  return { ...view, router };
}

const runs: AutomationRun[] = [
  makeRun("r1", 1),
  makeRun("r2", 2),
  makeRun("r3", 3),
  makeRun("r4", 4, {
    state: "skipped",
    reason: "Rules and the agents they start followed each other 3 times. The chain ends here",
  }),
];

it("shows chain step only for depths 2 and 3 in English", async () => {
  mockApi({
    "GET /projects/project-1/automations/rule-1/runs": runs,
  });
  renderWithClient(<RunsDialog automation={automation} onClose={() => {}} />);

  const step2 = await screen.findByText("Chain step 2 of 3");
  expect(step2).toHaveAttribute(
    "title",
    "Triggered by another automation or an agent it started (limit: 3).",
  );
  expect(screen.getByText("Chain step 3 of 3")).toBeTruthy();
  expect(screen.queryByText(/Chain step 1 of 3/)).toBeNull();
  expect(screen.queryByText(/Chain step 4 of 3/)).toBeNull();
  expect(
    screen.getByText(
      "Rules and the agents they start followed each other 3 times. The chain ends here",
    ),
  ).toBeTruthy();
});

it("shows chain step only for depths 2 and 3 in Turkish", async () => {
  await loadLocale("tr");
  setLocale("tr");
  mockApi({
    "GET /projects/project-1/automations/rule-1/runs": runs,
  });
  renderWithClient(<RunsDialog automation={automation} onClose={() => {}} />);

  const step2 = await screen.findByText("Zincir adımı 2/3");
  expect(step2).toHaveAttribute(
    "title",
    "Başka bir otomasyon ya da başlattığı agent tarafından tetiklendi (sınır: 3).",
  );
  expect(screen.getByText("Zincir adımı 3/3")).toBeTruthy();
  expect(screen.queryByText(/Zincir adımı 1\/3/)).toBeNull();
  expect(screen.queryByText(/Zincir adımı 4\/3/)).toBeNull();
  expect(
    screen.getByText(
      "Otomasyonlar ve başlattıkları agent'lar 3 kez birbirini izledi. Zincir burada bitiyor",
    ),
  ).toBeTruthy();
});

it("shows triggering event, field, and actor for each run", async () => {
  mockApi({
    "GET /workspaces/workspace-1/people": [makeUser({ id: "user-1", name: "Ada Lovelace" })],
    "GET /projects/project-1/automations/rule-1/runs": [
      makeRun("r1", 1, { on: "issue.changed", field: "status_id", actor_id: "user-1" }),
      makeRun("r2", 1, { on: "issue.changed", field: "field:cf-1", actor_id: "user-1" }),
      makeRun("r3", 1, {
        on: "issue.changed",
        field: "field:deleted-cf",
        actor_id: "missing-user",
      }),
      makeRun("r4", 1, { on: "pull.failed", actor_id: null }),
      makeRun("r5", 1, { on: "issue.overdue", actor_id: null }),
      makeRun("r6", 1, { on: "schedule", actor_id: null }),
    ],
  });
  renderRunsDialogWithContext();

  expect(await screen.findByText("Issue changed (Status) · Ada Lovelace")).toBeInTheDocument();
  expect(screen.getByText("Issue changed (Severity) · Ada Lovelace")).toBeInTheDocument();
  expect(screen.getByText("Issue changed (custom field) · Deleted user")).toBeInTheDocument();
  expect(screen.getByText("Pull request checks failed · GitHub")).toBeInTheDocument();
  expect(screen.getByText("Issue overdue · Kura")).toBeInTheDocument();
  expect(screen.getByText("On a schedule")).toBeInTheDocument();
});

it("shows the causing automation instead of the person whose rights it used", async () => {
  mockApi({
    "GET /workspaces/workspace-1/people": [
      makeUser({ id: "user-1", name: "Ben Carter" }),
      makeUser({ id: "agent-1", name: "Coder Bot", kind: "agent" }),
    ],
    "GET /projects/project-1/automations/rule-1/runs": [
      makeRun("r1", 2, {
        on: "comment.created",
        actor_id: "user-1",
        automation: "Triage urgent bugs",
      }),
      makeRun("r2", 2, {
        on: "issue.changed",
        field: "start_date",
        actor_id: null,
        automation: "Triage urgent bugs",
      }),
      makeRun("r3", 2, {
        on: "comment.created",
        actor_id: "agent-1",
      }),
      makeRun("r4", 1, {
        on: "comment.created",
        actor_id: "user-1",
      }),
    ],
  });
  renderRunsDialogWithContext();

  expect(await screen.findByText("Comment added · Triage urgent bugs")).toBeInTheDocument();
  expect(screen.getByText("Issue changed (Start date) · Triage urgent bugs")).toBeInTheDocument();
  expect(screen.getByText("Comment added · Coder Bot")).toBeInTheDocument();
  expect(screen.getByText("Comment added · Ben Carter")).toBeInTheDocument();
  expect(screen.getAllByText(/Ben Carter/)).toHaveLength(1);
  expect(screen.queryByText(/Kura/)).toBeNull();
});

it("warns when work was given to an agent without a runner in English and Turkish", async () => {
  const noRunnerRuns: AutomationRun[] = [
    makeRun("r1", 1, {
      steps: [{ do: "start_agent", note: "The agent has it, but has no runner that starts it" }],
    }),
    makeRun("r2", 1, {
      steps: [
        {
          do: "create_issue",
          note: "Created WEB-9. The agent has it, but has no runner that starts it",
        },
      ],
    }),
    makeRun("r3", 1, {
      steps: [{ do: "start_agent", note: "The agent starts" }],
    }),
  ];
  mockApi({
    "GET /workspaces/workspace-1/people": [],
    "GET /projects/project-1/automations/rule-1/runs": noRunnerRuns,
  });
  const first = renderRunsDialogWithContext();
  expect(await screen.findAllByText("Done (no runner)")).toHaveLength(2);
  expect(screen.getAllByText("Done").filter((el) => el.tagName === "SPAN")).toHaveLength(1);
  first.unmount();

  await loadLocale("tr");
  setLocale("tr");
  mockApi({
    "GET /workspaces/workspace-1/people": [],
    "GET /projects/project-1/automations/rule-1/runs": noRunnerRuns,
  });
  renderRunsDialogWithContext();
  expect(await screen.findAllByText("Tamamlandı (runner yok)")).toHaveLength(2);
  expect(screen.getAllByText("Tamamlandı").filter((el) => el.tagName === "SPAN")).toHaveLength(1);
});

it("filters runs on the server and links failed runs to the automation page", async () => {
  const user = userEvent.setup();
  let closed = false;
  const calls = mockApi({
    "GET /workspaces/workspace-1/people": [],
    "GET /projects/project-1/automations/rule-1/runs": ({ query }: ApiCall) => {
      if (query.state === "failed") {
        return [makeRun("rf", 1, { state: "failed", reason: "Action 1: Boom" })];
      }
      if (query.state === "skipped") return [];
      return [makeRun("rd", 1, { state: "done" })];
    },
  });
  const { router } = renderRunsDialogWithContext(() => {
    closed = true;
  });

  await screen.findByText("Done");
  await user.click(screen.getByRole("radio", { name: "Skipped" }));
  expect(await screen.findByText("No matching runs.")).toBeInTheDocument();
  expect(calls.some((c) => c.path.endsWith("/runs") && c.query.state === "skipped")).toBe(true);

  await user.click(screen.getByRole("radio", { name: "Failed" }));
  const link = await screen.findByRole("link", { name: "Open automation" });
  expect(link).toHaveAttribute("href", "/settings/w/acme/p/WEB/automations/rule-1");
  await user.click(link);
  await waitFor(() =>
    expect(router.state.location.pathname).toBe("/settings/w/acme/p/WEB/automations/rule-1"),
  );
  expect(closed).toBe(true);
});

it("filters queued runs in English and Turkish and formats starts_at in the automation zone with a separator", async () => {
  const user = userEvent.setup();
  const startsAt = Date.UTC(2027, 0, 4, 6, 0); // 09:00 Europe/Istanbul, 06:00 UTC
  const queuedRun = makeRun("rq", 1, {
    state: "queued",
    on: "issue.overdue",
    more: 3,
    starts_at: startsAt,
    created_at: Date.now() - 2 * 60_000,
    ended_at: null,
  });
  const calls = mockApi({
    "GET /workspaces/workspace-1/people": [],
    "GET /projects/project-1/automations/rule-1/runs": ({ query }: ApiCall) =>
      query.state === "queued" || !query.state ? [queuedRun] : [],
  });
  mockBrowserZone("UTC");
  const first = renderRunsDialogWithContext(undefined, {
    ...automation,
    runs_as_time_zone: "Europe/Istanbul",
  });

  const startsText = await screen.findByText("starts Jan 4, 2027, 9:00 AM (Europe/Istanbul)");
  expect(startsText.parentElement?.textContent).toBe(
    "starts Jan 4, 2027, 9:00 AM (Europe/Istanbul)·2 minutes ago",
  );
  await user.click(screen.getByRole("radio", { name: "Queued" }));
  await waitFor(() =>
    expect(calls.some((c) => c.path.endsWith("/runs") && c.query.state === "queued")).toBe(true),
  );
  first.unmount();

  // Turkish queued filter and start time.
  await loadLocale("tr");
  setLocale("tr");
  const trCalls = mockApi({
    "GET /workspaces/workspace-1/people": [],
    "GET /projects/project-1/automations/rule-1/runs": [queuedRun],
  });
  const second = renderRunsDialogWithContext(undefined, {
    ...automation,
    runs_as_time_zone: "Europe/Istanbul",
  });
  const trStarts = await screen.findByText("4 Oca 2027 09:00 (Europe/Istanbul) başlar");
  expect(trStarts.parentElement?.textContent).toBe(
    "4 Oca 2027 09:00 (Europe/Istanbul) başlar·2 dakika önce",
  );
  await user.click(screen.getByRole("radio", { name: "Sırada" }));
  await waitFor(() =>
    expect(trCalls.some((c) => c.path.endsWith("/runs") && c.query.state === "queued")).toBe(true),
  );
  second.unmount();

  // Unknown zone falls back to browser time without throwing or naming the unknown zone.
  setLocale("en");
  mockApi({
    "GET /workspaces/workspace-1/people": [],
    "GET /projects/project-1/automations/rule-1/runs": [queuedRun],
  });
  renderRunsDialogWithContext(undefined, {
    ...automation,
    runs_as_time_zone: "Mars/Olympus",
  });
  const fallback = formatDateTime(startsAt);
  expect(await screen.findByText(`starts ${fallback}`)).toBeInTheDocument();
});
