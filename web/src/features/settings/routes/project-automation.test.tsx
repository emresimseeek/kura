import { createBrowserHistory } from "@tanstack/react-router";
import { act, render, screen, waitFor, within } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { expect, it, vi } from "vitest";
import { keys } from "@/api/keys";
import { createQueryClient } from "@/api/query-client";
import type { Automation, AutomationTrial } from "@/api/types";
import { App } from "@/app";
import { createAppRouter } from "@/router";
import { watchSession } from "@/session";
import {
  instance,
  makeAccount,
  makeProject,
  makeProjectDetail,
  makeUser,
  makeWorkspace,
} from "@/test/fixtures";
import { type ApiCall, mockApi, problem } from "@/test/mock-api";
import { renderApp } from "@/test/render";

const sampleRule: Automation = {
  id: "rule-1",
  project_id: "project-1",
  name: "Triage urgent bugs",
  enabled: true,
  trigger: { on: "issue.created" },
  condition: {},
  actions: [
    { do: "comment", text: "First comment" },
    { do: "notify", to: ["managers"], text: "Second note" },
  ],
  after_rules: false,
  max_per_hour: 60,
  runs_as: "user-1",
  runs_as_time_zone: null,
  created_by: "user-1",
  off_reason: null,
  failures: 0,
  next_run_at: null,
  last_run_at: Date.UTC(2026, 0, 15, 8, 30),
  revision: 1,
  created_at: Date.UTC(2026, 0, 15, 8),
  updated_at: Date.UTC(2026, 0, 15, 8),
};

const latestRule: Automation = {
  ...sampleRule,
  name: "Triage urgent bugs (updated)",
  enabled: false,
  actions: [
    { do: "comment", text: "Server comment" },
    { do: "notify", to: ["managers"], text: "Server note" },
  ],
  max_per_hour: 120,
  revision: 2,
};

function baseRoutes(
  overrides: Record<string, unknown> = {},
  access: "manage" | "write" | "read" = "manage",
) {
  return {
    "GET /instance": instance,
    "GET /me": makeAccount(),
    "GET /me/notifications": { unread: 0, items: [] },
    "GET /workspaces": [makeWorkspace()],
    "GET /workspaces/workspace-1/projects": [makeProject({ access })],
    "GET /projects/project-1": makeProjectDetail({ access }),
    "GET /workspaces/workspace-1/labels": [],
    "GET /workspaces/workspace-1/members": [{ user: makeUser(), role: "owner", joined_at: 1 }],
    "GET /projects/project-1/sprints": [],
    "GET /projects/project-1/releases": [],
    "GET /projects/project-1/automations": [sampleRule],
    "GET /projects/project-1/automations/rule-1": sampleRule,
    "GET /projects/project-1/automations/rule-1/runs": [],
    ...overrides,
  };
}

it("shows a message when an automation does not exist", async () => {
  mockApi(
    baseRoutes({
      "GET /projects/project-1/automations/missing": problem(404, "not_found", "Not found"),
    }),
  );
  renderApp("/settings/w/acme/p/WEB/automations/missing");
  expect(await screen.findByRole("heading", { name: "Automation not found" })).toBeInTheDocument();
  expect(screen.getByRole("link", { name: "Back to automations" })).toHaveAttribute(
    "href",
    "/settings/w/acme/p/WEB/automations",
  );
});

it("navigates from the list to new and existing automation pages without a modal", async () => {
  mockApi(baseRoutes());
  const { router } = renderApp("/settings/w/acme/p/WEB/automations");
  await screen.findByText("Triage urgent bugs");
  await userEvent.click(screen.getByRole("link", { name: "Triage urgent bugs" }));
  await waitFor(() =>
    expect(router.state.location.pathname).toBe("/settings/w/acme/p/WEB/automations/rule-1"),
  );
  expect(screen.queryByRole("dialog")).not.toBeInTheDocument();
});

it("folds empty conditions, advanced settings, and actions, and opens them on server errors", async () => {
  mockApi(
    baseRoutes({
      "PATCH /projects/project-1/automations/rule-1": problem(
        422,
        "invalid",
        "Action 2: notify needs text and to",
      ),
    }),
  );
  renderApp("/settings/w/acme/p/WEB/automations/rule-1");
  await screen.findByLabelText("Name");

  // Empty If, default Advanced, and both actions of a 2-action rule start folded.
  expect(screen.queryByLabelText("Comment text")).not.toBeInTheDocument();
  expect(screen.queryByLabelText("Message")).not.toBeInTheDocument();
  expect(screen.queryByLabelText("Most runs per hour")).not.toBeInTheDocument();
  expect(screen.queryByText("Optional. Leave empty to match every issue.")).not.toBeInTheDocument();

  await userEvent.click(screen.getByRole("button", { name: "Save" }));
  expect(await screen.findByLabelText("Message")).toBeInTheDocument();
  expect(screen.getByText(/notify needs text and to/i)).toBeInTheDocument();
});

it("opens folded condition and advanced sections when the server reports an error in them", async () => {
  mockApi(
    baseRoutes({
      "PATCH /projects/project-1/automations/rule-1": problem(
        422,
        "invalid",
        'The condition does not know "bad"; max_per_hour is 1 to 500',
      ),
    }),
  );
  renderApp("/settings/w/acme/p/WEB/automations/rule-1");
  await screen.findByLabelText("Name");
  expect(screen.queryByText("Optional. Leave empty to match every issue.")).not.toBeInTheDocument();
  expect(screen.queryByLabelText("Most runs per hour")).not.toBeInTheDocument();

  await userEvent.click(screen.getByRole("button", { name: "Save" }));
  expect(
    await screen.findByText("Optional. Leave empty to match every issue."),
  ).toBeInTheDocument();
  expect(screen.getByLabelText("Most runs per hour")).toBeInTheDocument();
});

it("asks before leaving with unsaved changes and loses nothing on Escape or switching tabs", async () => {
  mockApi(baseRoutes());
  const { router } = renderApp("/settings/w/acme/p/WEB/automations/rule-1");
  const nameField = await screen.findByLabelText("Name");
  await userEvent.clear(nameField);
  await userEvent.type(nameField, "Edited title");

  // Pressing Escape does nothing and keeps the typed text.
  await userEvent.keyboard("{Escape}");
  expect(nameField).toHaveValue("Edited title");

  // Closing the tab warns through beforeunload.
  const unload = new Event("beforeunload", { cancelable: true });
  window.dispatchEvent(unload);
  expect(unload.defaultPrevented).toBe(true);

  // Switching to Runs tab stays on the same path and preserves edits.
  await userEvent.click(screen.getByRole("tab", { name: "Runs" }));
  await screen.findByText("No runs yet.");
  expect(screen.queryByRole("alertdialog")).not.toBeInTheDocument();
  await userEvent.click(screen.getByRole("tab", { name: "Edit" }));
  expect(screen.getByLabelText("Name")).toHaveValue("Edited title");

  // Leaving via Cancel asks first; Cancel in dialog keeps the user on the page.
  await userEvent.click(screen.getAllByRole("button", { name: "Cancel" })[0] as HTMLElement);
  const cancelDialog = await screen.findByRole("alertdialog", { name: "Leave without saving?" });
  await userEvent.click(within(cancelDialog).getByRole("button", { name: "Cancel" }));
  expect(router.state.location.pathname).toBe("/settings/w/acme/p/WEB/automations/rule-1");
  expect(screen.getByLabelText("Name")).toHaveValue("Edited title");

  // Leaving via the breadcrumb Automations link also asks first; Leave exits.
  await userEvent.click(
    within(screen.getByRole("navigation", { name: "Breadcrumb" })).getByRole("link", {
      name: "Automations",
    }),
  );
  const backDialog = await screen.findByRole("alertdialog", { name: "Leave without saving?" });
  await userEvent.click(within(backDialog).getByRole("button", { name: "Leave" }));
  await waitFor(() =>
    expect(router.state.location.pathname).toBe("/settings/w/acme/p/WEB/automations"),
  );
});

it("asks before leaving through the settings menu with unsaved changes", async () => {
  mockApi(baseRoutes());
  const { router } = renderApp("/settings/w/acme/p/WEB/automations/rule-1");
  const nameField = await screen.findByLabelText("Name");
  await userEvent.type(nameField, " draft");

  await userEvent.click(screen.getByRole("link", { name: "Types and statuses" }));
  const dialog = await screen.findByRole("alertdialog", { name: "Leave without saving?" });
  await userEvent.click(within(dialog).getByRole("button", { name: "Leave" }));
  await waitFor(() =>
    expect(router.state.location.pathname).toBe("/settings/w/acme/p/WEB/workflow"),
  );
});

it("creates a new automation at /new and navigates to its own address", async () => {
  const created: Automation = { ...sampleRule, id: "rule-new", name: "Auto comment" };
  mockApi(
    baseRoutes({
      "POST /projects/project-1/automations": created,
      "GET /projects/project-1/automations/rule-new": created,
      "GET /projects/project-1/automations/rule-new/runs": [],
    }),
  );
  const { router } = renderApp("/settings/w/acme/p/WEB/automations/new");
  const nameField = await screen.findByLabelText("Name");
  await userEvent.type(nameField, "Auto comment");
  await userEvent.type(screen.getByLabelText("Comment text"), "Welcome!");
  await userEvent.click(screen.getByRole("button", { name: "Create" }));
  await waitFor(() =>
    expect(router.state.location.pathname).toBe("/settings/w/acme/p/WEB/automations/rule-new"),
  );
});

it("handles stale conflicts by keeping the draft, comparing with latest, or reloading", async () => {
  let patchCount = 0;
  let currentServer = sampleRule;
  const calls = mockApi({
    ...baseRoutes(),
    "GET /projects/project-1/automations/rule-1": () => currentServer,
    "PATCH /projects/project-1/automations/rule-1": (req: ApiCall) => {
      patchCount += 1;
      if (patchCount === 1) {
        currentServer = latestRule;
        return problem(409, "stale", "Someone else changed this");
      }
      const body = req.body as { name: string; revision: number };
      currentServer = { ...latestRule, name: body.name, revision: body.revision + 1 };
      return currentServer;
    },
  });

  renderApp("/settings/w/acme/p/WEB/automations/rule-1");
  const nameField = await screen.findByLabelText("Name");
  await userEvent.clear(nameField);
  await userEvent.type(nameField, "My local draft");
  await userEvent.click(screen.getByRole("button", { name: "Save" }));

  // Banner appears and typed draft stays untouched.
  expect(
    await screen.findByText(
      "Someone else changed this automation. Reloading discards your unsaved edits.",
    ),
  ).toBeInTheDocument();
  expect(screen.getByLabelText("Name")).toHaveValue("My local draft");

  // 1) Compare with latest shows both draft and server values.
  await userEvent.click(screen.getByRole("button", { name: "Compare with latest" }));
  const compare = await screen.findByRole("dialog", { name: "Compare with latest" });
  expect(within(compare).getByText("My local draft")).toBeInTheDocument();
  expect(within(compare).getByText("Triage urgent bugs (updated)")).toBeInTheDocument();
  await userEvent.click(
    within(compare).getAllByRole("button", { name: "Close" }).at(-1) as HTMLElement,
  );

  // 2) Keep my draft keeps local text and lets the next Save send latest revision (2).
  await userEvent.click(screen.getByRole("button", { name: "Keep my draft" }));
  await waitFor(() =>
    expect(
      screen.queryByText(
        "Someone else changed this automation. Reloading discards your unsaved edits.",
      ),
    ).not.toBeInTheDocument(),
  );
  expect(screen.getByLabelText("Name")).toHaveValue("My local draft");
  await userEvent.click(screen.getByRole("button", { name: "Save" }));
  await waitFor(() => expect(calls.filter((c) => c.method === "PATCH")).toHaveLength(2));
  expect(calls.filter((c) => c.method === "PATCH")[1]?.body).toMatchObject({
    name: "My local draft",
    revision: 2,
  });
});

it("confirms before discarding edits and reloading the latest automation", async () => {
  let currentServer = sampleRule;
  mockApi({
    ...baseRoutes(),
    "GET /projects/project-1/automations/rule-1": () => currentServer,
    "PATCH /projects/project-1/automations/rule-1": () => {
      currentServer = latestRule;
      return problem(409, "stale", "Someone else changed this");
    },
  });

  renderApp("/settings/w/acme/p/WEB/automations/rule-1");
  const nameField = await screen.findByLabelText("Name");
  await userEvent.clear(nameField);
  await userEvent.type(nameField, "My local draft");
  await userEvent.click(screen.getByRole("button", { name: "Save" }));

  await screen.findByRole("button", { name: "Reload and discard" });
  await userEvent.click(screen.getByRole("button", { name: "Reload and discard" }));
  const confirm = await screen.findByRole("alertdialog", { name: "Discard your changes?" });
  await userEvent.click(within(confirm).getByRole("button", { name: "Cancel" }));
  expect(screen.getByLabelText("Name")).toHaveValue("My local draft");

  await userEvent.click(screen.getByRole("button", { name: "Reload and discard" }));
  const confirmAgain = await screen.findByRole("alertdialog", { name: "Discard your changes?" });
  await userEvent.click(within(confirmAgain).getByRole("button", { name: "Reload and discard" }));
  await waitFor(() =>
    expect(screen.getByLabelText("Name")).toHaveValue("Triage urgent bugs (updated)"),
  );
});

it("keeps the draft when the automation was deleted during a conflict", async () => {
  let deleted = false;
  mockApi({
    ...baseRoutes(),
    "GET /projects/project-1/automations/rule-1": () =>
      deleted ? problem(404, "not_found", "Not found") : sampleRule,
    "PATCH /projects/project-1/automations/rule-1": () => {
      deleted = true;
      return problem(409, "stale", "Someone else changed this");
    },
  });

  renderApp("/settings/w/acme/p/WEB/automations/rule-1");
  const nameField = await screen.findByLabelText("Name");
  await userEvent.type(nameField, " draft");
  await userEvent.click(screen.getByRole("button", { name: "Save" }));
  expect(
    await screen.findByText(
      "This automation was deleted while you were editing. Your draft is still here.",
    ),
  ).toBeInTheDocument();
  expect(screen.getByLabelText("Name")).toHaveValue("Triage urgent bugs draft");
});

it("shows trial results immediately on Try and switches to the Trial tab on narrow screens", async () => {
  const trialAnswer: AutomationTrial = {
    days: 7,
    matched: 3,
    runs: 1,
    partly: false,
    issues: [{ issue_id: "issue-1", key: "WEB-1", title: "Fix crash", at: Date.UTC(2026, 0, 15) }],
  };
  mockApi(baseRoutes({ "POST /projects/project-1/automations/try": trialAnswer }));

  renderApp("/settings/w/acme/p/WEB/automations/rule-1");
  await screen.findByLabelText("Name");
  const tryButtons = screen.getAllByRole("button", { name: "Try" });
  await userEvent.click(tryButtons[0] as HTMLElement);
  expect(await screen.findByText("Fix crash")).toBeInTheDocument();
  expect(screen.getByText("Trial (last 7 days)")).toBeInTheDocument();
  expect(screen.getByRole("tab", { name: /Trial/ })).toHaveAttribute("aria-selected", "true");
});

it("lets a reader open an automation and read all fields without edit controls", async () => {
  mockApi(baseRoutes({}, "read"));
  renderApp("/settings/w/acme/p/WEB/automations/rule-1");
  await screen.findByText("Only people who can write in this project can change automations.");
  expect(
    within(screen.getByRole("main")).getByRole("heading", { level: 1, name: "Triage urgent bugs" }),
  ).toBeInTheDocument();
  expect(screen.queryByRole("button", { name: "Save" })).not.toBeInTheDocument();
  expect(screen.queryByRole("button", { name: "Cancel" })).not.toBeInTheDocument();
  expect(screen.queryByRole("button", { name: "Try" })).not.toBeInTheDocument();
  expect(screen.queryByRole("button", { name: "Delete automation" })).not.toBeInTheDocument();

  // Reader can expand folded actions and read their text.
  await userEvent.click(screen.getByRole("button", { name: "Show action 1" }));
  expect(screen.getByText("First comment")).toBeInTheDocument();
  await userEvent.click(screen.getByRole("button", { name: "Show action 2" }));
  expect(screen.getByText("Second note")).toBeInTheDocument();
});

it("blocks readers from creating a new automation at /new", async () => {
  mockApi(baseRoutes({}, "read"));
  renderApp("/settings/w/acme/p/WEB/automations/new");
  expect(await screen.findByText("Cannot create automation")).toBeInTheDocument();
  expect(screen.getByRole("link", { name: "Back to automations" })).toBeInTheDocument();
});

it("asks before leaving on browser Back with unsaved changes", async () => {
  mockApi(baseRoutes());
  // createMemoryHistory skips blockers on back(), so use browser history to exercise popstate.
  const prevHref = window.location.href;
  window.history.replaceState(null, "", "/settings/w/acme/p/WEB/automations");
  vi.stubGlobal(
    "WebSocket",
    class {
      close() {}
    },
  );
  const history = createBrowserHistory();
  const queryClient = createQueryClient();
  queryClient.setDefaultOptions({ queries: { retry: false } });
  const router = createAppRouter(queryClient, history);
  watchSession(queryClient, router);
  const view = render(<App router={router} queryClient={queryClient} />);
  try {
    await screen.findByText("Triage urgent bugs");
    await userEvent.click(screen.getByRole("link", { name: "Triage urgent bugs" }));
    const nameField = await screen.findByLabelText("Name");
    await userEvent.type(nameField, " draft");

    router.history.back();
    const dialog = await screen.findByRole("alertdialog", { name: "Leave without saving?" });
    await userEvent.click(within(dialog).getByRole("button", { name: "Cancel" }));
    expect(router.state.location.pathname).toBe("/settings/w/acme/p/WEB/automations/rule-1");
    expect(screen.getByLabelText("Name")).toHaveValue("Triage urgent bugs draft");

    router.history.back();
    const confirmLeave = await screen.findByRole("alertdialog", { name: "Leave without saving?" });
    await userEvent.click(within(confirmLeave).getByRole("button", { name: "Leave" }));
    await waitFor(() =>
      expect(router.state.location.pathname).toBe("/settings/w/acme/p/WEB/automations"),
    );
  } finally {
    view.unmount();
    history.destroy();
    window.history.replaceState(null, "", prevHref);
  }
});

it("keeps the page and draft mounted if the automation is deleted and invalidated", async () => {
  let deleted = false;
  mockApi({
    ...baseRoutes(),
    "GET /projects/project-1/automations/rule-1": () =>
      deleted ? problem(404, "not_found", "Not found") : sampleRule,
  });

  const { queryClient } = renderApp("/settings/w/acme/p/WEB/automations/rule-1");
  const nameField = await screen.findByLabelText("Name");
  await userEvent.type(nameField, " kept draft");

  deleted = true;
  await act(async () => {
    await queryClient.invalidateQueries({ queryKey: keys.project("project-1") });
  });

  expect(
    await screen.findByText(
      "This automation was deleted while you were editing. Your draft is still here.",
    ),
  ).toBeInTheDocument();
  expect(screen.getByLabelText("Name")).toHaveValue("Triage urgent bugs kept draft");
  expect(screen.queryByRole("heading", { name: "Automation not found" })).not.toBeInTheDocument();
});

it("keeps text typed while an update save is in flight and leaves it unsaved", async () => {
  let resolveSave!: (value: Automation) => void;
  let patchCount = 0;
  const calls = mockApi({
    ...baseRoutes(),
    "PATCH /projects/project-1/automations/rule-1": (req: ApiCall) => {
      patchCount += 1;
      const body = req.body as { name: string; revision: number };
      if (patchCount === 1) {
        return new Promise<Automation>((resolve) => {
          resolveSave = resolve;
        });
      }
      return { ...sampleRule, name: body.name, revision: body.revision + 1 };
    },
  });

  renderApp("/settings/w/acme/p/WEB/automations/rule-1");
  const nameField = await screen.findByLabelText("Name");
  await userEvent.clear(nameField);
  await userEvent.type(nameField, "First");
  await userEvent.click(screen.getByRole("button", { name: "Save" }));
  await waitFor(() => expect(calls.filter((c) => c.method === "PATCH")).toHaveLength(1));

  await userEvent.type(nameField, " plus");
  await act(async () => {
    resolveSave({ ...sampleRule, name: "First", revision: 2 });
  });

  expect(await screen.findByText("Automation saved")).toBeInTheDocument();
  expect(screen.getByLabelText("Name")).toHaveValue("First plus");

  const unload = new Event("beforeunload", { cancelable: true });
  window.dispatchEvent(unload);
  expect(unload.defaultPrevented).toBe(true);

  await userEvent.click(screen.getByRole("button", { name: "Save" }));
  await waitFor(() => expect(calls.filter((c) => c.method === "PATCH")).toHaveLength(2));
  expect(calls.filter((c) => c.method === "PATCH")[1]?.body).toMatchObject({
    name: "First plus",
    revision: 2,
  });
});

it("keeps text typed while creating a new automation and saves it as an update", async () => {
  let resolveCreate!: (value: Automation) => void;
  const calls = mockApi({
    ...baseRoutes(),
    "POST /projects/project-1/automations": () =>
      new Promise<Automation>((resolve) => {
        resolveCreate = resolve;
      }),
    "PATCH /projects/project-1/automations/rule-new": (req: ApiCall) => {
      const body = req.body as { name: string; revision: number };
      return { ...sampleRule, id: "rule-new", name: body.name, revision: body.revision + 1 };
    },
    "GET /projects/project-1/automations/rule-new": {
      ...sampleRule,
      id: "rule-new",
      name: "Created later",
      revision: 2,
    },
    "GET /projects/project-1/automations/rule-new/runs": [],
  });

  const { router } = renderApp("/settings/w/acme/p/WEB/automations/new");
  const nameField = await screen.findByLabelText("Name");
  await userEvent.type(nameField, "Created");
  await userEvent.type(screen.getByLabelText("Comment text"), "Hello");
  await userEvent.click(screen.getByRole("button", { name: "Create" }));
  await waitFor(() => expect(calls.filter((c) => c.method === "POST")).toHaveLength(1));

  await userEvent.type(nameField, " later");
  await act(async () => {
    resolveCreate({
      ...sampleRule,
      id: "rule-new",
      name: "Created",
      actions: [{ do: "comment", text: "Hello" }],
      revision: 1,
    });
  });

  expect(await screen.findByText("Automation created")).toBeInTheDocument();
  expect(router.state.location.pathname).toBe("/settings/w/acme/p/WEB/automations/new");
  expect(screen.getByLabelText("Name")).toHaveValue("Created later");

  await userEvent.click(screen.getByRole("button", { name: "Save" }));
  await waitFor(() => expect(calls.filter((c) => c.method === "PATCH")).toHaveLength(1));
  expect(calls.filter((c) => c.method === "PATCH")[0]?.body).toMatchObject({
    name: "Created later",
    revision: 1,
  });
  await waitFor(() =>
    expect(router.state.location.pathname).toBe("/settings/w/acme/p/WEB/automations/rule-new"),
  );
});

it("adopts newer server data when clean and keeps the draft when dirty", async () => {
  let currentServer: Automation = sampleRule;
  mockApi({
    ...baseRoutes(),
    "GET /projects/project-1/automations/rule-1": () => currentServer,
  });

  const { queryClient } = renderApp("/settings/w/acme/p/WEB/automations/rule-1");
  expect(await screen.findByLabelText("Name")).toHaveValue("Triage urgent bugs");

  // While clean, both form fields and side-column facts adopt the newer server state.
  currentServer = {
    ...sampleRule,
    name: "Server renamed",
    failures: 2,
    off_reason: "Stopped by limit",
    revision: 2,
  };
  await act(async () => {
    await queryClient.invalidateQueries({ queryKey: keys.automation("project-1", "rule-1") });
  });
  await waitFor(() => expect(screen.getByLabelText("Name")).toHaveValue("Server renamed"));
  expect(screen.getByText("2 failed runs in a row")).toBeInTheDocument();
  expect(screen.getByText("Stopped by limit")).toBeInTheDocument();

  // While dirty, the draft stays intact while side-column facts still update.
  await userEvent.type(screen.getByLabelText("Name"), " local");
  currentServer = {
    ...currentServer,
    name: "Server third",
    failures: 4,
    off_reason: "Disabled after failures",
    revision: 3,
  };
  await act(async () => {
    await queryClient.invalidateQueries({ queryKey: keys.automation("project-1", "rule-1") });
  });
  await waitFor(() => expect(screen.getByText("4 failed runs in a row")).toBeInTheDocument());
  expect(screen.getByText("Disabled after failures")).toBeInTheDocument();
  expect(screen.getByLabelText("Name")).toHaveValue("Server renamed local");
});

it("remounts From and To text fields for custom field triggers on reload and discard", async () => {
  const initialCustom: Automation = {
    ...sampleRule,
    trigger: { on: "issue.changed", field: "field:f1", from: ["alpha"], to: ["beta"] },
    actions: [{ do: "comment", text: "Hello" }],
  };
  const updatedCustom: Automation = {
    ...initialCustom,
    trigger: { on: "issue.changed", field: "field:f1", from: ["server-a"], to: ["server-b"] },
    revision: 2,
  };
  let currentServer = initialCustom;
  mockApi({
    ...baseRoutes(),
    "GET /projects/project-1/automations": [initialCustom],
    "GET /projects/project-1/automations/rule-1": () => currentServer,
    "PATCH /projects/project-1/automations/rule-1": () => {
      currentServer = updatedCustom;
      return problem(409, "stale", "Someone else changed this");
    },
  });

  renderApp("/settings/w/acme/p/WEB/automations/rule-1");
  const fromField = await screen.findByLabelText("From");
  const toField = screen.getByLabelText("To");
  await userEvent.clear(fromField);
  await userEvent.type(fromField, "discard-a");
  await userEvent.clear(toField);
  await userEvent.type(toField, "discard-b");

  await userEvent.click(screen.getByRole("button", { name: "Save" }));
  await screen.findByRole("button", { name: "Reload and discard" });
  await userEvent.click(screen.getByRole("button", { name: "Reload and discard" }));
  const confirm = await screen.findByRole("alertdialog", { name: "Discard your changes?" });
  await userEvent.click(within(confirm).getByRole("button", { name: "Reload and discard" }));

  await waitFor(() => expect(screen.getByLabelText("From")).toHaveValue("server-a"));
  expect(screen.getByLabelText("To")).toHaveValue("server-b");
});

it("switches to Edit and shows an inline error when Create is clicked on Trial with an invalid field", async () => {
  mockApi(baseRoutes());
  renderApp("/settings/w/acme/p/WEB/automations/new");
  const nameField = await screen.findByLabelText("Name");
  await userEvent.type(nameField, "Missing comment");
  await userEvent.type(screen.getByLabelText("Comment text"), "Temporary");

  await userEvent.click(screen.getAllByRole("button", { name: "Try" })[0] as HTMLElement);
  expect(screen.getByRole("tab", { name: /Trial/ })).toHaveAttribute("aria-selected", "true");

  await userEvent.click(screen.getByRole("tab", { name: "Edit" }));
  await userEvent.clear(screen.getByLabelText("Comment text"));
  await userEvent.click(screen.getByRole("tab", { name: /Trial/ }));
  expect(screen.getByRole("tab", { name: /Trial/ })).toHaveAttribute("aria-selected", "true");

  await userEvent.click(screen.getByRole("button", { name: "Create" }));
  await waitFor(() =>
    expect(screen.getByRole("tab", { name: "Edit" })).toHaveAttribute("aria-selected", "true"),
  );
  expect(await screen.findByText("Enter comment text.")).toBeInTheDocument();
  expect(screen.getByLabelText("Comment text")).toHaveAttribute("aria-invalid", "true");
});

it("compares create_issue status differences and shows condition names instead of raw IDs", async () => {
  const detail = makeProjectDetail();
  const statusA = detail.statuses[0];
  const statusB = detail.statuses[1];
  const baseCreate: Automation = {
    ...sampleRule,
    condition: { status_id: statusA?.id ?? "s1" },
    actions: [{ do: "create_issue", title: "Follow up", status_id: statusA?.id ?? "s1" }],
  };
  const remoteCreate: Automation = {
    ...baseCreate,
    condition: { status_id: statusB?.id ?? "s2" },
    actions: [{ do: "create_issue", title: "Follow up", status_id: statusB?.id ?? "s2" }],
    revision: 2,
  };
  let currentServer = baseCreate;
  mockApi({
    ...baseRoutes({
      "GET /projects/project-1": detail,
      "GET /projects/project-1/automations": [baseCreate],
      "GET /projects/project-1/automations/rule-1": () => currentServer,
      "PATCH /projects/project-1/automations/rule-1": () => {
        currentServer = remoteCreate;
        return problem(409, "stale", "Someone else changed this");
      },
    }),
  });

  renderApp("/settings/w/acme/p/WEB/automations/rule-1");
  await screen.findByLabelText("Name");
  await userEvent.click(screen.getByRole("button", { name: "Save" }));
  await screen.findByRole("button", { name: "Compare with latest" });
  await userEvent.click(screen.getByRole("button", { name: "Compare with latest" }));

  const compare = await screen.findByRole("dialog", { name: "Compare with latest" });
  expect(within(compare).getAllByText("Changed")).toHaveLength(2);
  expect(within(compare).getByText(`Status: ${statusA?.name}`)).toBeInTheDocument();
  expect(within(compare).getByText(`Status: ${statusB?.name}`)).toBeInTheDocument();
  expect(
    within(compare).getByText(new RegExp(`Create "Follow up"[\\s\\S]*Status: ${statusA?.name}`)),
  ).toBeInTheDocument();
  expect(
    within(compare).getByText(new RegExp(`Create "Follow up"[\\s\\S]*Status: ${statusB?.name}`)),
  ).toBeInTheDocument();
  expect(within(compare).queryByText(/status_id:/)).not.toBeInTheDocument();
});

it("shows loading, error retry, and deleted states inside the compare dialog", async () => {
  let getCount = 0;
  let releaseSecond!: () => void;
  const secondGate = new Promise<void>((resolve) => {
    releaseSecond = resolve;
  });
  mockApi({
    ...baseRoutes(),
    "GET /projects/project-1/automations/rule-1": async () => {
      getCount += 1;
      if (getCount === 1) return sampleRule;
      if (getCount === 2) return problem(500, "internal", "Server error");
      if (getCount === 3) {
        await secondGate;
        return problem(500, "internal", "Still down");
      }
      return problem(404, "not_found", "Not found");
    },
    "PATCH /projects/project-1/automations/rule-1": () =>
      problem(409, "stale", "Someone else changed this"),
  });

  renderApp("/settings/w/acme/p/WEB/automations/rule-1");
  await screen.findByLabelText("Name");
  await userEvent.click(screen.getByRole("button", { name: "Save" }));
  await screen.findByText(/Server error|unexpected error/i);

  await userEvent.click(screen.getByRole("button", { name: "Compare with latest" }));
  const dialog = await screen.findByRole("dialog", { name: "Compare with latest" });
  expect(await within(dialog).findByRole("status")).toBeInTheDocument();

  releaseSecond();
  expect(await within(dialog).findByRole("alert")).toBeInTheDocument();

  await userEvent.click(within(dialog).getByRole("button", { name: "Try again" }));
  expect(
    await within(dialog).findByText(
      "This automation was deleted while you were editing. Your draft is still here.",
    ),
  ).toBeInTheDocument();
  expect(within(dialog).queryByRole("button", { name: "Keep my draft" })).not.toBeInTheDocument();
  expect(
    within(dialog).queryByRole("button", { name: "Reload and discard" }),
  ).not.toBeInTheDocument();
});

it("keeps asking to leave and warns about unsaved changes when write access is revoked mid-edit", async () => {
  let access: "manage" | "read" = "manage";
  mockApi({
    ...baseRoutes(),
    "GET /workspaces/workspace-1/projects": () => [makeProject({ access })],
    "GET /projects/project-1": () => makeProjectDetail({ access }),
  });

  const { router, queryClient } = renderApp("/settings/w/acme/p/WEB/automations/rule-1");
  const nameField = await screen.findByLabelText("Name");
  await userEvent.type(nameField, " unsaved");

  access = "read";
  await act(async () => {
    await queryClient.invalidateQueries({ queryKey: keys.project("project-1") });
    await queryClient.invalidateQueries({ queryKey: keys.projects("workspace-1") });
  });

  expect(
    await screen.findByText("Your unsaved draft is still shown below. You can no longer save it."),
  ).toBeInTheDocument();
  expect(
    within(screen.getByRole("main")).getByText("Triage urgent bugs unsaved"),
  ).toBeInTheDocument();

  await userEvent.click(
    within(screen.getByRole("navigation", { name: "Breadcrumb" })).getByRole("link", {
      name: "Automations",
    }),
  );
  const dialog = await screen.findByRole("alertdialog", { name: "Leave without saving?" });
  await userEvent.click(within(dialog).getByRole("button", { name: "Cancel" }));
  expect(router.state.location.pathname).toBe("/settings/w/acme/p/WEB/automations/rule-1");
});

it("opens folded If on deleted custom field errors from the server", async () => {
  const customRule: Automation = {
    ...sampleRule,
    condition: { "field.f1": "old" },
    actions: [{ do: "comment", text: "Hello" }],
  };
  mockApi({
    ...baseRoutes({
      "GET /projects/project-1/automations": [customRule],
      "GET /projects/project-1/automations/rule-1": customRule,
      "PATCH /projects/project-1/automations/rule-1": () =>
        problem(422, "invalid", '"f1" is no custom field of this project'),
    }),
  });

  renderApp("/settings/w/acme/p/WEB/automations/rule-1");
  await screen.findByLabelText("Name");

  // Fold If manually, then save -> deleted custom field error re-opens If.
  await userEvent.click(screen.getByRole("button", { name: /If.*1 active/ }));
  expect(screen.queryByText("field.f1")).not.toBeInTheDocument();
  await userEvent.click(screen.getByRole("button", { name: "Save" }));
  const restored = await screen.findByText("field.f1");
  expect(restored.closest("li")).toHaveTextContent("field.f1: old");
});

it("opens folded start_agent actions inline when two agents would start", async () => {
  const twoAgentsRule: Automation = {
    ...sampleRule,
    actions: [
      { do: "start_agent", agent_id: "assignee" },
      { do: "start_agent", agent_id: "assignee" },
    ],
  };
  const calls = mockApi({
    ...baseRoutes({
      "GET /projects/project-1/automations": [twoAgentsRule],
      "GET /projects/project-1/automations/rule-1": twoAgentsRule,
    }),
  });

  renderApp("/settings/w/acme/p/WEB/automations/rule-1");
  await screen.findByLabelText("Name");

  // Both start_agent actions start folded; inline validation opens both of them without calling PATCH.
  expect(screen.queryAllByLabelText("Agent")).toHaveLength(0);
  await userEvent.click(screen.getByRole("button", { name: "Save" }));
  await waitFor(() => expect(screen.getAllByLabelText("Agent")).toHaveLength(2));
  expect(screen.getAllByText("An automation starts at most one agent.")).toHaveLength(2);
  expect(calls.some((c) => c.method === "PATCH")).toBe(false);
});

it.each(["read", "archived"] as const)(
  "keeps the /new draft, alert, and leave guard when project becomes %s mid-edit",
  async (mode) => {
    let access: "manage" | "read" = "manage";
    let archivedAt: number | null = null;
    mockApi({
      ...baseRoutes(),
      "GET /workspaces/workspace-1/projects": () => [
        makeProject({ access, archived_at: archivedAt }),
      ],
      "GET /projects/project-1": () => makeProjectDetail({ access, archived_at: archivedAt }),
    });

    const { router, queryClient } = renderApp("/settings/w/acme/p/WEB/automations/new");
    const nameField = await screen.findByLabelText("Name");
    await userEvent.type(nameField, "New draft");
    await userEvent.type(screen.getByLabelText("Comment text"), "Draft comment");

    if (mode === "read") {
      access = "read";
    } else {
      archivedAt = Date.UTC(2026, 0, 20);
    }
    await act(async () => {
      await queryClient.invalidateQueries({ queryKey: keys.project("project-1") });
      await queryClient.invalidateQueries({ queryKey: keys.projects("workspace-1") });
    });

    expect(
      await screen.findByText(
        "Your unsaved draft is still shown below. You can no longer save it.",
      ),
    ).toBeInTheDocument();
    expect(
      screen.getByText(
        mode === "read"
          ? "Only people who can write in this project can change automations."
          : "This project is archived. Restore it to change automations.",
      ),
    ).toBeInTheDocument();
    expect(screen.queryByText("Cannot create automation")).not.toBeInTheDocument();
    expect(within(screen.getByRole("main")).getByText("New draft")).toBeInTheDocument();
    expect(within(screen.getByRole("main")).getByText("Draft comment")).toBeInTheDocument();

    const unload = new Event("beforeunload", { cancelable: true });
    window.dispatchEvent(unload);
    expect(unload.defaultPrevented).toBe(true);

    await userEvent.click(
      within(screen.getByRole("navigation", { name: "Breadcrumb" })).getByRole("link", {
        name: "Automations",
      }),
    );
    const dialog = await screen.findByRole("alertdialog", { name: "Leave without saving?" });
    await userEvent.click(within(dialog).getByRole("button", { name: "Cancel" }));
    expect(router.state.location.pathname).toBe("/settings/w/acme/p/WEB/automations/new");

    if (mode === "archived") {
      archivedAt = null;
      await act(async () => {
        await queryClient.invalidateQueries({ queryKey: keys.project("project-1") });
        await queryClient.invalidateQueries({ queryKey: keys.projects("workspace-1") });
      });
      await waitFor(() =>
        expect(
          screen.queryByText("Your unsaved draft is still shown below. You can no longer save it."),
        ).not.toBeInTheDocument(),
      );
      expect(screen.getByLabelText("Name")).toHaveValue("New draft");
      expect(screen.getByLabelText("Comment text")).toHaveValue("Draft comment");
    }
  },
);

it("keeps follow-up edits after Create when write access is revoked on /new", async () => {
  let resolveCreate!: (value: Automation) => void;
  let access: "manage" | "read" = "manage";
  const calls = mockApi({
    ...baseRoutes(),
    "GET /workspaces/workspace-1/projects": () => [makeProject({ access })],
    "GET /projects/project-1": () => makeProjectDetail({ access }),
    "POST /projects/project-1/automations": () =>
      new Promise<Automation>((resolve) => {
        resolveCreate = resolve;
      }),
  });

  const { router, queryClient } = renderApp("/settings/w/acme/p/WEB/automations/new");
  const nameField = await screen.findByLabelText("Name");
  await userEvent.type(nameField, "Created");
  await userEvent.type(screen.getByLabelText("Comment text"), "Hello");
  await userEvent.click(screen.getByRole("button", { name: "Create" }));
  await waitFor(() => expect(calls.filter((c) => c.method === "POST")).toHaveLength(1));

  await userEvent.type(nameField, " follow-up");
  await act(async () => {
    resolveCreate({
      ...sampleRule,
      id: "rule-new",
      name: "Created",
      actions: [{ do: "comment", text: "Hello" }],
      revision: 1,
    });
  });

  expect(await screen.findByText("Automation created")).toBeInTheDocument();
  access = "read";
  await act(async () => {
    await queryClient.invalidateQueries({ queryKey: keys.project("project-1") });
    await queryClient.invalidateQueries({ queryKey: keys.projects("workspace-1") });
  });

  expect(
    await screen.findByText("Your unsaved draft is still shown below. You can no longer save it."),
  ).toBeInTheDocument();
  expect(within(screen.getByRole("main")).getByText("Created follow-up")).toBeInTheDocument();
  expect(router.state.location.pathname).toBe("/settings/w/acme/p/WEB/automations/new");

  await userEvent.click(
    within(screen.getByRole("navigation", { name: "Breadcrumb" })).getByRole("link", {
      name: "Automations",
    }),
  );
  const dialog = await screen.findByRole("alertdialog", { name: "Leave without saving?" });
  await userEvent.click(within(dialog).getByRole("button", { name: "Cancel" }));
  expect(router.state.location.pathname).toBe("/settings/w/acme/p/WEB/automations/new");
});
