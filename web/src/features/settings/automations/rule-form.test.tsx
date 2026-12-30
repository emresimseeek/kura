import { screen, waitFor, within } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { afterEach, expect, it, vi } from "vitest";
import type { Automation, AutomationTrial } from "@/api/types";
import { loadLocale, setLocale } from "@/i18n";
import { formatDateTime } from "@/lib/format";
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

const rule: Automation = {
  id: "rule-1",
  project_id: "project-1",
  name: "Rule",
  enabled: true,
  trigger: { on: "issue.changed", field: "field:f1", from: ["1,5"] },
  condition: {},
  actions: [{ do: "comment", text: "Hello" }],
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

function baseRoutes(overrides: Record<string, unknown> = {}, locale: "en" | "tr" = "en") {
  return {
    "GET /instance": instance,
    "GET /me": makeAccount({ locale }),
    "GET /me/notifications": { unread: 0, items: [] },
    "GET /workspaces": [makeWorkspace()],
    "GET /workspaces/workspace-1/projects": [makeProject()],
    "GET /projects/project-1": makeProjectDetail(),
    "GET /workspaces/workspace-1/labels": [],
    "GET /workspaces/workspace-1/members": [],
    "GET /workspaces/workspace-1/agents": [],
    "GET /workspaces/workspace-1/people": [],
    "GET /projects/project-1/sprints": [],
    "GET /projects/project-1/releases": [],
    "GET /projects/project-1/automations": [rule],
    "GET /projects/project-1/automations/rule-1": rule,
    "GET /projects/project-1/automations/rule-1/runs": [],
    ...overrides,
  };
}

it("sends the values as they were typed", async () => {
  const calls = mockApi({
    ...baseRoutes(),
    "PATCH /projects/project-1/automations/rule-1": { ...rule, revision: 2 },
  });
  renderApp("/settings/w/acme/p/WEB/automations/rule-1");
  const toField = await screen.findByLabelText("To");
  await userEvent.type(toField, "Very big, 8");
  await userEvent.click(screen.getByRole("button", { name: "Save" }));
  await waitFor(() => expect(calls.some((c) => c.method === "PATCH")).toBe(true));
  expect(calls.find((c) => c.method === "PATCH")?.body).toMatchObject({
    trigger: { from: ["1,5"], to: ["Very big", "8"] },
  });
});

it("says why a rule cannot be created", async () => {
  mockApi({
    ...baseRoutes(),
    "POST /projects/project-1/automations": problem(409, "limit_reached", "At most 50 automations"),
  });
  renderApp("/settings/w/acme/p/WEB/automations/new");
  const nameField = await screen.findByLabelText("Name");
  await userEvent.type(nameField, "New");
  await userEvent.type(screen.getByLabelText("Comment text"), "Hello");
  await userEvent.click(screen.getByRole("button", { name: "Create" }));
  expect(await screen.findByText(/at most 50/i)).toBeTruthy();
  expect(screen.queryByText(/Someone else changed/)).toBeNull();
});

const trialAnswer: AutomationTrial = {
  days: 7,
  matched: 2,
  runs: 1,
  partly: false,
  issues: [
    { issue_id: "issue-1", key: "WEB-1", title: "Crash on save", at: Date.UTC(2026, 0, 15) },
  ],
};

it("validates max per hour inline in the active language for both Try and Save without clamping", async () => {
  const calls = mockApi({
    ...baseRoutes(),
    "POST /projects/project-1/automations/try": trialAnswer,
    "PATCH /projects/project-1/automations/rule-1": { ...rule, revision: 2 },
  });
  renderApp("/settings/w/acme/p/WEB/automations/rule-1");
  await screen.findByLabelText("Name");
  const form = document.getElementById("automation-rule-form") as HTMLFormElement;
  expect(form).toHaveAttribute("novalidate");

  await userEvent.click(
    within(document.getElementById("automation-section-advanced") as HTMLElement).getByRole(
      "button",
      { name: /Advanced/ },
    ),
  );
  const limitField = screen.getByLabelText("Most runs per hour");

  for (const bad of ["999", "0", "-5", "12.5", ""]) {
    await userEvent.clear(limitField);
    if (bad) await userEvent.type(limitField, bad);

    await userEvent.click(screen.getAllByRole("button", { name: "Try" })[0] as HTMLElement);
    expect(await screen.findByText("Enter a whole number from 1 to 500.")).toBeInTheDocument();
    expect(limitField).toHaveAttribute("aria-invalid", "true");
    expect(limitField).toHaveValue(bad);

    await userEvent.click(screen.getByRole("button", { name: "Save" }));
    expect(await screen.findByText("Enter a whole number from 1 to 500.")).toBeInTheDocument();
    expect(limitField).toHaveValue(bad);
  }
  expect(calls.some((c) => c.method === "POST" || c.method === "PATCH")).toBe(false);

  // Valid value clears the error and is sent unchanged.
  await userEvent.clear(limitField);
  await userEvent.type(limitField, "120");
  await waitFor(() =>
    expect(screen.queryByText("Enter a whole number from 1 to 500.")).not.toBeInTheDocument(),
  );
  await userEvent.click(screen.getByRole("button", { name: "Save" }));
  await waitFor(() => expect(calls.some((c) => c.method === "PATCH")).toBe(true));
  expect(calls.find((c) => c.method === "PATCH")?.body).toMatchObject({ max_per_hour: 120 });
});

it("shows validation errors in Turkish and opens Advanced when folded", async () => {
  await loadLocale("tr");
  setLocale("tr");
  const calls = mockApi(baseRoutes({}, "tr"));
  renderApp("/settings/w/acme/p/WEB/automations/rule-1");
  await screen.findByLabelText("Ad");
  await userEvent.click(screen.getByRole("button", { name: /Gelişmiş/ }));
  const limitField = screen.getByLabelText("Saatlik en fazla çalışma");
  await userEvent.clear(limitField);
  await userEvent.type(limitField, "999");
  await userEvent.click(screen.getByRole("button", { name: /Gelişmiş/ }));
  expect(screen.queryByLabelText("Saatlik en fazla çalışma")).not.toBeInTheDocument();

  await userEvent.click(screen.getByRole("button", { name: "Kaydet" }));
  expect(await screen.findByText("1 ile 500 arasında bir tam sayı gir.")).toBeInTheDocument();
  expect(screen.getByLabelText("Saatlik en fazla çalışma")).toHaveValue("999");
  expect(calls.some((c) => c.method === "PATCH")).toBe(false);
});

it("requires Name on Save but lets Try run without Name", async () => {
  const calls = mockApi({
    ...baseRoutes(),
    "POST /projects/project-1/automations/try": trialAnswer,
  });
  renderApp("/settings/w/acme/p/WEB/automations/new");
  await screen.findByLabelText("Name");
  await userEvent.type(screen.getByLabelText("Comment text"), "Hello");

  await userEvent.click(screen.getByRole("button", { name: "Create" }));
  expect(await screen.findByText("Enter a name.")).toBeInTheDocument();
  expect(
    calls.some((c) => c.method === "POST" && c.path === "/projects/project-1/automations"),
  ).toBe(false);

  await userEvent.click(screen.getAllByRole("button", { name: "Try" })[0] as HTMLElement);
  await waitFor(() =>
    expect(calls.some((c) => c.path === "/projects/project-1/automations/try")).toBe(true),
  );
  const tryCall = calls.find((c) => c.path === "/projects/project-1/automations/try");
  expect(tryCall?.body).not.toHaveProperty("name");
});

it("restricts published release triggers to compatible actions, recipients, placeholders, and hides If", async () => {
  const calls = mockApi({
    ...baseRoutes(),
    "POST /projects/project-1/automations/try": trialAnswer,
    "POST /projects/project-1/automations": { ...rule, id: "rule-rel" },
  });
  renderApp("/settings/w/acme/p/WEB/automations/new");
  const nameField = await screen.findByLabelText("Name");
  await userEvent.type(nameField, "Release note");

  // Switch Event to Release published while the default Comment is still empty.
  await userEvent.click(screen.getByLabelText("Event"));
  await userEvent.click(await screen.findByRole("option", { name: "Release published" }));

  // If section is hidden, empty Comment becomes Create issue, sub-issue is hidden, only {{date}} is offered.
  expect(screen.queryByRole("button", { name: /^If/ })).not.toBeInTheDocument();
  expect(screen.getByLabelText("Title")).toBeInTheDocument();
  expect(screen.queryByLabelText("Create as sub-issue")).not.toBeInTheDocument();
  expect(screen.getAllByText("Placeholders: {{date}}").length).toBeGreaterThanOrEqual(1);

  // Action kind dropdown offers only Create issue and Notify.
  const actionType = screen.getByRole("combobox", { name: "Action 1 type" });
  await userEvent.click(actionType);
  const options = await screen.findAllByRole("option");
  expect(options.map((o) => o.textContent)).toEqual(["Create issue", "Notify"]);
  await userEvent.keyboard("{Escape}");

  // {{key}} in title is rejected inline for both Try and Save.
  const titleField = screen.getByLabelText("Title");
  await userEvent.type(titleField, "Shipped {{{{key}}");
  expect(titleField).toHaveValue("Shipped {{key}}");
  await userEvent.click(screen.getAllByRole("button", { name: "Try" })[0] as HTMLElement);
  expect(
    await screen.findByText("There is no issue here for {{key}} or {{title}}."),
  ).toBeInTheDocument();
  await userEvent.click(screen.getByRole("button", { name: "Create" }));
  expect(
    await screen.findByText("There is no issue here for {{key}} or {{title}}."),
  ).toBeInTheDocument();
  expect(calls.some((c) => c.method === "POST")).toBe(false);

  // Switch to Notify: Assignee and Reporter are not offered.
  await userEvent.click(screen.getByRole("combobox", { name: "Action 1 type" }));
  await userEvent.click(await screen.findByRole("option", { name: "Notify" }));
  expect(screen.queryByRole("button", { name: "Assignee" })).not.toBeInTheDocument();
  expect(screen.queryByRole("button", { name: "Reporter" })).not.toBeInTheDocument();
  expect(screen.getByRole("button", { name: "Project managers" })).toBeInTheDocument();

  // Adding a second action adds Create issue, not Comment.
  await userEvent.click(screen.getByRole("button", { name: "Add action" }));
  expect(await screen.findByLabelText("Title")).toBeInTheDocument();
});

it("keeps non-empty incompatible actions and restores conditions when switching away from Release published", async () => {
  const condRule: Automation = {
    ...rule,
    trigger: { on: "issue.created" },
    condition: { priority: "high" },
    actions: [{ do: "comment", text: "Keep my comment" }],
  };
  mockApi(
    baseRoutes({
      "GET /projects/project-1/automations": [condRule],
      "GET /projects/project-1/automations/rule-1": condRule,
    }),
  );
  renderApp("/settings/w/acme/p/WEB/automations/rule-1");
  await screen.findByLabelText("Comment text");

  await userEvent.click(screen.getByLabelText("Event"));
  await userEvent.click(await screen.findByRole("option", { name: "Release published" }));

  expect(screen.queryByRole("button", { name: /^If/ })).not.toBeInTheDocument();
  expect(
    screen.getByText("Conditions are not used for a published release and will not be saved."),
  ).toBeInTheDocument();
  expect(screen.getByLabelText("Comment text")).toHaveValue("Keep my comment");

  await userEvent.click(screen.getByRole("button", { name: "Save" }));
  expect(
    await screen.findByText("A published release has no issue. Choose Create issue or Notify."),
  ).toBeInTheDocument();

  // Switching back restores the condition and clears the error.
  await userEvent.click(screen.getByLabelText("Event"));
  await userEvent.click(await screen.findByRole("option", { name: "Issue created" }));
  expect(await screen.findByRole("button", { name: /If.*1 active/ })).toBeInTheDocument();
  expect(screen.getByLabelText("Comment text")).toHaveValue("Keep my comment");
  await waitFor(() =>
    expect(
      screen.queryByText("A published release has no issue. Choose Create issue or Notify."),
    ).not.toBeInTheDocument(),
  );
});

it("clears placeholder, recipient, schedule, and single-agent errors when their cause is removed", async () => {
  // 1) Release placeholder and recipient errors clear when switching back to Issue created.
  const multiRule: Automation = {
    ...rule,
    trigger: { on: "release.released" },
    condition: {},
    actions: [
      { do: "create_issue", title: "Shipped {{key}}" },
      { do: "notify", to: ["assignee"], text: "Done" },
    ],
  };
  mockApi(
    baseRoutes({
      "GET /projects/project-1/automations": [multiRule],
      "GET /projects/project-1/automations/rule-1": multiRule,
    }),
  );
  const firstView = renderApp("/settings/w/acme/p/WEB/automations/rule-1");
  await screen.findByLabelText("Name");
  await userEvent.click(screen.getByRole("button", { name: "Save" }));
  expect(
    await screen.findByText("There is no issue here for {{key}} or {{title}}."),
  ).toBeInTheDocument();
  expect(
    screen.getByText("A published release has no assignee or reporter. Remove them."),
  ).toBeInTheDocument();

  await userEvent.click(screen.getByLabelText("Event"));
  await userEvent.click(await screen.findByRole("option", { name: "Issue created" }));
  await waitFor(() => {
    expect(
      screen.queryByText("There is no issue here for {{key}} or {{title}}."),
    ).not.toBeInTheDocument();
    expect(
      screen.queryByText("A published release has no assignee or reporter. Remove them."),
    ).not.toBeInTheDocument();
  });
  firstView.unmount();

  // 2) Conditionless schedule action error clears once a condition is added.
  const scheduleRule: Automation = {
    ...rule,
    trigger: { on: "schedule", every: "1d", time: "09:00" },
    condition: {},
    actions: [{ do: "comment", text: "Reminder" }],
  };
  mockApi(
    baseRoutes({
      "GET /projects/project-1/automations": [scheduleRule],
      "GET /projects/project-1/automations/rule-1": scheduleRule,
    }),
  );
  const secondView = renderApp("/settings/w/acme/p/WEB/automations/rule-1");
  await screen.findByLabelText("Comment text");
  await userEvent.click(screen.getByRole("button", { name: "Save" }));
  expect(
    await screen.findByText(
      "This action needs an issue. Choose Create issue or Notify, or add a condition under If.",
    ),
  ).toBeInTheDocument();

  await userEvent.click(screen.getByRole("button", { name: /^If/ }));
  await userEvent.click(screen.getByRole("button", { name: /Priority: Any/ }));
  await userEvent.click(await screen.findByRole("option", { name: "High" }));
  await userEvent.keyboard("{Escape}");
  await waitFor(() =>
    expect(
      screen.queryByText(
        "This action needs an issue. Choose Create issue or Notify, or add a condition under If.",
      ),
    ).not.toBeInTheDocument(),
  );
  secondView.unmount();

  // 3) Single-agent error clears from the remaining action when one is removed.
  const twoAgents: Automation = {
    ...rule,
    trigger: { on: "issue.created" },
    actions: [
      { do: "start_agent", agent_id: "assignee" },
      { do: "start_agent", agent_id: "assignee" },
    ],
  };
  mockApi(
    baseRoutes({
      "GET /projects/project-1/automations": [twoAgents],
      "GET /projects/project-1/automations/rule-1": twoAgents,
    }),
  );
  renderApp("/settings/w/acme/p/WEB/automations/rule-1");
  await screen.findByLabelText("Name");
  await userEvent.click(screen.getByRole("button", { name: "Save" }));
  expect(await screen.findAllByText("An automation starts at most one agent.")).toHaveLength(2);

  await userEvent.click(screen.getByRole("button", { name: "Remove action 2" }));
  await waitFor(() =>
    expect(screen.queryByText("An automation starts at most one agent.")).not.toBeInTheDocument(),
  );
});

it("validates conditionless schedule actions and recipients, and unlocks them once a condition is added", async () => {
  const scheduleNotifyRule: Automation = {
    ...rule,
    trigger: { on: "schedule", every: "1d", time: "09:00" },
    condition: { priority: "high" },
    actions: [{ do: "notify", to: ["assignee"], text: "Check due work" }],
  };
  mockApi(
    baseRoutes({
      "GET /projects/project-1/automations": [scheduleNotifyRule],
      "GET /projects/project-1/automations/rule-1": scheduleNotifyRule,
    }),
  );
  renderApp("/settings/w/acme/p/WEB/automations/rule-1");
  await screen.findByLabelText("Message");

  // With a condition, Assignee is available as a toggle button.
  expect(screen.getByRole("button", { name: "Assignee" })).toBeInTheDocument();

  // Remove the priority condition so the schedule has no issue.
  await userEvent.click(screen.getByRole("button", { name: /Priority is: High/ }));
  await userEvent.click(await screen.findByRole("option", { name: /High/ }));
  await userEvent.keyboard("{Escape}");

  // Assignee stays visible as a removable chip with an inline error instead of vanishing silently.
  expect(screen.queryByRole("button", { name: "Assignee" })).not.toBeInTheDocument();
  expect(screen.getByText("Assignee (needs an issue)")).toBeInTheDocument();
  expect(
    screen.getByText(
      "Assignee and reporter need an issue. Remove them or add a condition under If.",
    ),
  ).toBeInTheDocument();
});

it("omits Create as sub-issue from the preview and action summary when the trigger has no issue", async () => {
  const childRule: Automation = {
    ...rule,
    trigger: { on: "issue.created" },
    actions: [{ do: "create_issue", title: "Follow up", child: true }],
  };
  mockApi(
    baseRoutes({
      "GET /projects/project-1/automations": [childRule],
      "GET /projects/project-1/automations/rule-1": childRule,
    }),
  );
  renderApp("/settings/w/acme/p/WEB/automations/rule-1");
  await screen.findByLabelText("Title");

  expect(
    screen.getByText('When an issue is created, create sub-issue "Follow up"'),
  ).toBeInTheDocument();
  expect(screen.getByText('Create sub-issue "Follow up"')).toBeInTheDocument();

  await userEvent.click(screen.getByLabelText("Event"));
  await userEvent.click(await screen.findByRole("option", { name: "Release published" }));

  expect(screen.queryByLabelText("Create as sub-issue")).not.toBeInTheDocument();
  expect(screen.queryByText(/sub-issue/i)).not.toBeInTheDocument();
  expect(screen.getByText('When a release is published, create "Follow up"')).toBeInTheDocument();
  expect(screen.getByText('Create "Follow up"')).toBeInTheDocument();

  // Switching back preserves the checked option and restores the sub-issue wording.
  await userEvent.click(screen.getByLabelText("Event"));
  await userEvent.click(await screen.findByRole("option", { name: "Issue created" }));
  expect(screen.getByLabelText("Create as sub-issue")).toBeChecked();
  expect(screen.getByText('Create sub-issue "Follow up"')).toBeInTheDocument();
});

it("shows due in days hint and enforces 0 to 3650 integer limits on Try and Save", async () => {
  const setRule: Automation = {
    ...rule,
    trigger: { on: "issue.created" },
    actions: [{ do: "set" }],
  };
  const calls = mockApi(
    baseRoutes({
      "GET /projects/project-1/automations": [setRule],
      "GET /projects/project-1/automations/rule-1": setRule,
      "PATCH /projects/project-1/automations/rule-1": { ...setRule, revision: 2 },
    }),
  );
  renderApp("/settings/w/acme/p/WEB/automations/rule-1");
  const dueField = await screen.findByLabelText("Due in (days)");
  expect(screen.getByText("Days after the run (0 to 3650).")).toBeInTheDocument();

  // Empty Set fields is refused inline.
  await userEvent.click(screen.getByRole("button", { name: "Save" }));
  expect(await screen.findByText("Choose at least one field to change.")).toBeInTheDocument();

  for (const bad of ["-1", "3651", "1.5", "abc"]) {
    await userEvent.clear(dueField);
    await userEvent.type(dueField, bad);
    await userEvent.click(screen.getAllByRole("button", { name: "Try" })[0] as HTMLElement);
    expect(await screen.findByText("Enter a whole number from 0 to 3650.")).toBeInTheDocument();
    expect(dueField).toHaveValue(bad);
  }
  expect(calls.some((c) => c.method === "POST" || c.method === "PATCH")).toBe(false);

  await userEvent.clear(dueField);
  await userEvent.type(dueField, "3650");
  await userEvent.click(screen.getByRole("button", { name: "Save" }));
  await waitFor(() => expect(calls.some((c) => c.method === "PATCH")).toBe(true));
  expect(calls.find((c) => c.method === "PATCH")?.body).toMatchObject({
    actions: [{ do: "set", due_in_days: 3650 }],
  });
});

it("requires at least one notify recipient and uses Deleted user for unknown recipients", async () => {
  const notifyRule: Automation = {
    ...rule,
    trigger: { on: "issue.created" },
    actions: [{ do: "notify", to: ["managers", "missing-user-id"], text: "Heads up" }],
  };
  const calls = mockApi(
    baseRoutes({
      "GET /projects/project-1/automations": [notifyRule],
      "GET /projects/project-1/automations/rule-1": notifyRule,
    }),
  );
  renderApp("/settings/w/acme/p/WEB/automations/rule-1");
  await screen.findByLabelText("Message");

  expect(screen.getByText("Deleted user")).toBeInTheDocument();
  expect(screen.queryByText("missing-user-id")).not.toBeInTheDocument();

  await userEvent.click(screen.getByRole("button", { name: "Project managers" }));
  await userEvent.click(screen.getByRole("button", { name: "Remove Deleted user" }));
  await userEvent.click(screen.getAllByRole("button", { name: "Try" })[0] as HTMLElement);
  expect(await screen.findByText("Choose at least one recipient.")).toBeInTheDocument();

  await userEvent.click(screen.getByRole("button", { name: "Save" }));
  expect(await screen.findByText("Choose at least one recipient.")).toBeInTheDocument();
  expect(calls.some((c) => c.method === "POST" || c.method === "PATCH")).toBe(false);

  await userEvent.click(screen.getByRole("button", { name: "Project managers" }));
  expect(screen.queryByText("Choose at least one recipient.")).not.toBeInTheDocument();
});

it("keeps typed values when switching action kind and back, and restores removed actions with Undo", async () => {
  const twoActions: Automation = {
    ...rule,
    trigger: { on: "issue.created" },
    actions: [
      { do: "create_issue", title: "" },
      { do: "comment", text: "Second note" },
    ],
  };
  mockApi(
    baseRoutes({
      "GET /projects/project-1/automations": [twoActions],
      "GET /projects/project-1/automations/rule-1": twoActions,
    }),
  );
  renderApp("/settings/w/acme/p/WEB/automations/rule-1");
  await userEvent.click(await screen.findByRole("button", { name: "Show action 1" }));
  await userEvent.type(screen.getByLabelText("Title"), "Follow up bug");
  await userEvent.type(screen.getByLabelText("Due in (days)"), "5");

  await userEvent.click(screen.getByRole("combobox", { name: "Action 1 type" }));
  await userEvent.click(await screen.findByRole("option", { name: "Comment" }));
  await userEvent.type(screen.getByLabelText("Comment text"), "My temp comment");

  await userEvent.click(screen.getByRole("combobox", { name: "Action 1 type" }));
  await userEvent.click(await screen.findByRole("option", { name: "Create issue" }));
  expect(screen.getByLabelText("Title")).toHaveValue("Follow up bug");
  expect(screen.getByLabelText("Due in (days)")).toHaveValue("5");

  await userEvent.click(screen.getByRole("combobox", { name: "Action 1 type" }));
  await userEvent.click(await screen.findByRole("option", { name: "Comment" }));
  expect(screen.getByLabelText("Comment text")).toHaveValue("My temp comment");

  // Remove the second action and bring it back with Undo.
  await userEvent.click(screen.getByRole("button", { name: "Remove action 2" }));
  const undoBar = await screen.findByRole("status");
  expect(within(undoBar).getByText(/Action removed:/)).toBeInTheDocument();
  expect(screen.queryByRole("button", { name: "Show action 2" })).not.toBeInTheDocument();

  await userEvent.click(within(undoBar).getByRole("button", { name: "Undo" }));
  expect(await screen.findByRole("button", { name: "Show action 2" })).toBeInTheDocument();
  await userEvent.click(screen.getByRole("button", { name: "Show action 2" }));
  expect(screen.getByDisplayValue("Second note")).toBeInTheDocument();
});

it("marks the last trial outdated after edits, lets the user run it again, and clears stale trial errors", async () => {
  let tryCount = 0;
  mockApi(
    baseRoutes({
      "POST /projects/project-1/automations/try": () => {
        tryCount += 1;
        if (tryCount === 2) return problem(422, "invalid", "Action 1: comment needs text");
        return { ...trialAnswer, runs: tryCount };
      },
    }),
  );
  renderApp("/settings/w/acme/p/WEB/automations/rule-1");
  const commentField = await screen.findByLabelText("Comment text");

  await userEvent.click(screen.getAllByRole("button", { name: "Try" })[0] as HTMLElement);
  expect(await screen.findByText("Crash on save")).toBeInTheDocument();
  expect(
    screen.queryByText("Outdated — automation changed since last trial"),
  ).not.toBeInTheDocument();

  // Editing makes the last trial outdated; reverting clears the marker.
  await userEvent.type(commentField, "!");
  expect(screen.getByText("Outdated — automation changed since last trial")).toBeInTheDocument();
  await userEvent.keyboard("{Backspace}");
  expect(
    screen.queryByText("Outdated — automation changed since last trial"),
  ).not.toBeInTheDocument();

  // Editing again and clicking Run again gets a server error, which clears when the user edits again.
  await userEvent.type(commentField, " v2");
  await userEvent.click(screen.getByRole("button", { name: "Run again" }));
  expect(await screen.findByText(/comment needs text/i)).toBeInTheDocument();

  await userEvent.type(commentField, " v3");
  await waitFor(() => expect(screen.queryByText(/comment needs text/i)).not.toBeInTheDocument());

  await userEvent.click(screen.getAllByRole("button", { name: "Try" })[0] as HTMLElement);
  expect(await screen.findByText("2 triggered, 3 would run")).toBeInTheDocument();
  expect(
    screen.queryByText("Outdated — automation changed since last trial"),
  ).not.toBeInTheDocument();
});

it("keeps a trial fresh after Save when the server returns keys in a different order or trims values", async () => {
  const initialRule: Automation = {
    ...rule,
    trigger: { on: "issue.created" },
    actions: [{ do: "notify", to: ["managers"], text: "Hello" }],
  };
  mockApi(
    baseRoutes({
      "GET /projects/project-1/automations": [initialRule],
      "GET /projects/project-1/automations/rule-1": initialRule,
      "POST /projects/project-1/automations/try": trialAnswer,
      "PATCH /projects/project-1/automations/rule-1": {
        ...initialRule,
        trigger: { by: "people", on: "issue.created" } as Automation["trigger"],
        actions: [
          { do: "notify", text: "Hello", to: ["managers"] } as Automation["actions"][number],
          {
            do: "create_issue",
            due_in_days: 5,
            title: "Follow up",
          } as Automation["actions"][number],
        ],
        max_per_hour: 60,
        revision: 2,
      },
    }),
  );
  renderApp("/settings/w/acme/p/WEB/automations/rule-1");
  await screen.findByLabelText("Message");

  // Trigger with "Changed by" set first, plus Notify and Create issue with padded title/numbers.
  await userEvent.click(screen.getByLabelText("Changed by"));
  await userEvent.click(await screen.findByRole("option", { name: "People" }));
  await userEvent.click(screen.getByRole("button", { name: "Add action" }));
  await userEvent.click(screen.getByRole("combobox", { name: "Action 2 type" }));
  await userEvent.click(await screen.findByRole("option", { name: "Create issue" }));
  await userEvent.type(screen.getByLabelText("Title"), "  Follow up  ");
  await userEvent.type(screen.getByLabelText("Due in (days)"), "05");
  await userEvent.click(
    within(document.getElementById("automation-section-advanced") as HTMLElement).getByRole(
      "button",
      { name: /Advanced/ },
    ),
  );
  const limitField = screen.getByLabelText("Most runs per hour");
  await userEvent.clear(limitField);
  await userEvent.type(limitField, " 60");

  await userEvent.click(screen.getAllByRole("button", { name: "Try" })[0] as HTMLElement);
  expect(await screen.findByText("Crash on save")).toBeInTheDocument();

  await userEvent.click(screen.getByRole("button", { name: "Save" }));
  expect(await screen.findByText("Automation saved")).toBeInTheDocument();
  expect(
    screen.queryByText("Outdated — automation changed since last trial"),
  ).not.toBeInTheDocument();
});

it("warns before saving when an edit or enabling switches who the automation acts for, not on rename alone", async () => {
  const bob = makeUser({ id: "user-2", name: "Bob" });
  const otherRule: Automation = {
    ...rule,
    enabled: false,
    runs_as: "user-2",
  };
  const mira = makeUser({ id: "user-1", name: "Mira Stone" });
  mockApi(
    baseRoutes({
      "GET /workspaces/workspace-1/members": [
        { user: mira, role: "owner", joined_at: 1 },
        { user: bob, role: "admin", joined_at: 1 },
      ],
      "GET /workspaces/workspace-1/people": [mira, bob],
      "GET /projects/project-1/automations": [otherRule],
      "GET /projects/project-1/automations/rule-1": otherRule,
    }),
  );
  renderApp("/settings/w/acme/p/WEB/automations/rule-1");
  const nameField = await screen.findByLabelText("Name");
  await screen.findByText("Acts for Bob");

  // Rename alone does not take over runs_as.
  await userEvent.type(nameField, " renamed");
  expect(
    screen.queryByText(/Saving these changes switches this automation from/),
  ).not.toBeInTheDocument();

  // Enabling an off rule warns before saving.
  await userEvent.click(screen.getByRole("switch", { name: "Enabled" }));
  expect(
    screen.getByText("Saving these changes switches this automation from Bob to Mira Stone."),
  ).toBeInTheDocument();

  // Turning it back off clears the warning; changing an acting field shows it again.
  await userEvent.click(screen.getByRole("switch", { name: "Enabled" }));
  expect(
    screen.queryByText(/Saving these changes switches this automation from/),
  ).not.toBeInTheDocument();
  await userEvent.type(screen.getByLabelText("Comment text"), " updated");
  expect(
    screen.getByText("Saving these changes switches this automation from Bob to Mira Stone."),
  ).toBeInTheDocument();
});

it("warns on rename when cleaning the stored rule will change what the server keeps", async () => {
  const bob = makeUser({ id: "user-2", name: "Bob" });
  const mira = makeUser({ id: "user-1", name: "Mira Stone" });
  const rawRule: Automation = {
    ...rule,
    enabled: false,
    runs_as: "user-2",
    trigger: { on: "issue.created" },
    actions: [
      {
        do: "create_issue",
        title: "  Spaced title  ",
      },
    ],
  };
  mockApi(
    baseRoutes({
      "GET /workspaces/workspace-1/members": [
        { user: mira, role: "owner", joined_at: 1 },
        { user: bob, role: "admin", joined_at: 1 },
      ],
      "GET /workspaces/workspace-1/people": [mira, bob],
      "GET /projects/project-1/automations": [rawRule],
      "GET /projects/project-1/automations/rule-1": rawRule,
    }),
  );
  renderApp("/settings/w/acme/p/WEB/automations/rule-1");
  const nameField = await screen.findByLabelText("Name");
  await userEvent.type(nameField, " renamed");
  expect(
    screen.getByText("Saving these changes switches this automation from Bob to Mira Stone."),
  ).toBeInTheDocument();
});

it("warns when taking over an automation that currently has no actor", async () => {
  const orphanRule: Automation = { ...rule, runs_as: null };
  mockApi(
    baseRoutes({
      "GET /projects/project-1/automations": [orphanRule],
      "GET /projects/project-1/automations/rule-1": orphanRule,
    }),
  );
  renderApp("/settings/w/acme/p/WEB/automations/rule-1");
  await userEvent.type(await screen.findByLabelText("Comment text"), "!");
  expect(
    screen.getByText("Saving these changes makes this automation act for Mira Stone."),
  ).toBeInTheDocument();
});

it("resolves extra stored condition names and values and allows Undo on removal", async () => {
  const project = makeProjectDetail({
    fields: [
      {
        id: "cf-sev",
        project_id: "project-1",
        name: "Severity",
        type: "select",
        options: ["Low", "Critical"],
        hidden_options: [],
        default_value: null,
        required: false,
        rank: "a",
      },
    ],
  });
  const storedRule: Automation = {
    ...rule,
    trigger: { on: "issue.created" },
    condition: {
      "field.cf-sev": "Critical",
      sprint_id: "sp-1",
      parent_id: "issue-parent",
      blocked: "true",
      q: "crash",
    },
  };
  mockApi({
    ...baseRoutes({
      "GET /projects/project-1": project,
      "GET /projects/project-1/sprints": [
        {
          id: "sp-1",
          project_id: "project-1",
          name: "Sprint 12",
          goal: "",
          state: "active",
          start_date: null,
          end_date: null,
          created_at: 1,
          updated_at: 1,
        },
      ],
      "GET /issues/issue-parent": {
        id: "issue-parent",
        key: "WEB-42",
        title: "Login revamp",
      },
      "GET /projects/project-1/automations": [storedRule],
      "GET /projects/project-1/automations/rule-1": storedRule,
    }),
  });

  renderApp("/settings/w/acme/p/WEB/automations/rule-1");
  expect(await screen.findByText("Severity")).toBeInTheDocument();
  expect(screen.getByText("Critical")).toBeInTheDocument();
  expect(await screen.findByText("Sprint 12")).toBeInTheDocument();
  expect(await screen.findByText("WEB-42")).toBeInTheDocument();
  expect(screen.getByText("Login revamp")).toBeInTheDocument();
  expect(screen.getByText("Blocked")).toBeInTheDocument();
  expect(screen.getByText("crash")).toBeInTheDocument();
  expect(screen.queryByText("field.cf-sev")).not.toBeInTheDocument();
  expect(screen.queryByText("sp-1")).not.toBeInTheDocument();

  await userEvent.click(screen.getByRole("button", { name: "Remove Severity" }));
  expect(screen.queryByText("Critical")).not.toBeInTheDocument();
  const undoBar = await screen.findByRole("status");
  expect(within(undoBar).getByText("Condition removed: Severity")).toBeInTheDocument();

  await userEvent.click(within(undoBar).getByRole("button", { name: "Undo" }));
  expect(await screen.findByText("Critical")).toBeInTheDocument();
});

it("uses field-appropriate pickers and Empty choice for trigger From and To", async () => {
  const project = makeProjectDetail({
    fields: [
      {
        id: "cf-sev",
        project_id: "project-1",
        name: "Severity",
        type: "select",
        options: ["Low", "Critical"],
        hidden_options: [],
        default_value: null,
        required: false,
        rank: "a",
      },
      {
        id: "cf-score",
        project_id: "project-1",
        name: "Score",
        type: "number",
        options: [],
        hidden_options: [],
        default_value: null,
        required: false,
        rank: "b",
      },
    ],
  });
  const calls = mockApi({
    ...baseRoutes({
      "GET /projects/project-1": project,
      "GET /workspaces/workspace-1/issues": {
        items: [
          {
            id: "issue-7",
            key: "WEB-7",
            title: "Parent epic",
          },
        ],
        total: 1,
      },
      "GET /projects/project-1/automations/rule-1": {
        ...rule,
        trigger: { on: "issue.changed", field: "field:cf-sev" },
      },
      "PATCH /projects/project-1/automations/rule-1": { ...rule, revision: 2 },
    }),
  });

  renderApp("/settings/w/acme/p/WEB/automations/rule-1");
  await screen.findByLabelText("From");
  expect(screen.queryByText(/Use none for empty/)).not.toBeInTheDocument();

  // Select custom field uses dropdown with Empty and options.
  await userEvent.click(screen.getByRole("button", { name: /From: Any/ }));
  expect(await screen.findByRole("option", { name: "Empty" })).toBeInTheDocument();
  await userEvent.click(screen.getByRole("option", { name: "Critical" }));
  await userEvent.keyboard("{Escape}");

  // Number custom field uses numeric chip builder and Empty toggle, without submitting the form.
  await userEvent.click(screen.getByLabelText("Field"));
  await userEvent.click(await screen.findByRole("option", { name: "Score" }));
  const fromNum = screen.getByLabelText("From");
  await userEvent.type(fromNum, "abc{Enter}");
  expect(await screen.findByText("Enter a valid number.")).toBeInTheDocument();
  await userEvent.clear(fromNum);
  await userEvent.type(fromNum, "1,5{Enter}");
  expect(await screen.findByText("1.5")).toBeInTheDocument();
  await userEvent.click(screen.getAllByRole("button", { name: "Empty" })[1] as HTMLElement);
  expect(calls.some((c) => c.method === "PATCH")).toBe(false);

  // Save sends normalized "1.5" and "none".
  await userEvent.click(screen.getByRole("button", { name: "Save" }));
  await waitFor(() => expect(calls.some((c) => c.method === "PATCH")).toBe(true));
  expect(calls.find((c) => c.method === "PATCH")?.body).toMatchObject({
    trigger: { field: "field:cf-score", from: ["1.5"], to: ["none"] },
  });

  // Parent field uses IssuePicker with issue title and Empty option.
  await userEvent.click(screen.getByLabelText("Field"));
  await userEvent.click(await screen.findByRole("option", { name: "Parent" }));
  await userEvent.click(screen.getByRole("button", { name: "From" }));
  expect(await screen.findByRole("option", { name: "Empty" })).toBeInTheDocument();
  await userEvent.click(await screen.findByRole("option", { name: /WEB-7.*Parent epic/ }));
  expect(screen.getByText("Parent epic")).toBeInTheDocument();

  // Incomparable field shows explanation instead of From/To.
  await userEvent.click(screen.getByLabelText("Field"));
  await userEvent.click(await screen.findByRole("option", { name: "Description" }));
  expect(
    screen.getByText(
      "Any change to Description runs this automation. Previous values are not compared.",
    ),
  ).toBeInTheDocument();
  expect(screen.queryByLabelText("From")).not.toBeInTheDocument();
});

it("shows No change for set label pickers with label badges, None for create_issue, and explicit Is / Is not condition operator", async () => {
  const labels = [
    { id: "lbl-1", workspace_id: "workspace-1", name: "bug", color: "red", created_at: 1 },
  ];
  const setRule: Automation = {
    ...rule,
    trigger: { on: "issue.created" },
    condition: { priority: "high" },
    actions: [{ do: "set", add_label_ids: ["lbl-1"] }],
  };
  const calls = mockApi({
    ...baseRoutes({
      "GET /workspaces/workspace-1/labels": labels,
      "GET /projects/project-1/automations": [setRule],
      "GET /projects/project-1/automations/rule-1": setRule,
      "PATCH /projects/project-1/automations/rule-1": { ...setRule, revision: 2 },
    }),
  });

  renderApp("/settings/w/acme/p/WEB/automations/rule-1");
  await screen.findByLabelText("Remove labels");
  expect(screen.getByRole("button", { name: "Remove labels: No change" })).toBeInTheDocument();
  expect(screen.getAllByText("bug")).toHaveLength(2);
  expect(screen.getByRole("button", { name: "Remove label bug" })).toBeInTheDocument();

  // Condition operator sits after the dropdown, updates screen-reader name, and toggles negation.
  const prioButton = screen.getByRole("button", { name: "Priority is: High" });
  const opSelect = screen.getByRole("combobox", { name: "Priority match" });
  expect(
    prioButton.compareDocumentPosition(opSelect) & Node.DOCUMENT_POSITION_FOLLOWING,
  ).toBeTruthy();
  await userEvent.click(opSelect);
  await userEvent.click(await screen.findByRole("option", { name: "Is not" }));
  expect(screen.getByRole("button", { name: "Priority is not: High" })).toBeInTheDocument();

  await userEvent.click(screen.getByRole("button", { name: "Save" }));
  await waitFor(() => expect(calls.some((c) => c.method === "PATCH")).toBe(true));
  expect(calls.find((c) => c.method === "PATCH")?.body).toMatchObject({
    condition: { priority: "!high" },
  });

  // Switch action to Create issue: Add labels says None instead of Any.
  await userEvent.click(screen.getByRole("combobox", { name: "Action 1 type" }));
  await userEvent.click(await screen.findByRole("option", { name: "Create issue" }));
  expect(screen.getByRole("button", { name: "Add labels: None" })).toBeInTheDocument();
});

it("manages action focus on add/move, hides buttons on lone action, shows limit at 10, and marks agents without a runner", async () => {
  const mira = makeUser({ id: "user-1", name: "Mira Stone" });
  const disabledUser = makeUser({ id: "user-old", name: "Old User", disabled_at: 1 });
  const progAgent = makeUser({
    id: "agent-prog",
    name: "Builder",
    kind: "agent",
    agent_type: "program",
  });
  const unlinkedRunner = makeUser({
    id: "agent-unlinked",
    name: "IdleBot",
    kind: "agent",
    agent_type: "runner",
  });
  const readyRunner = makeUser({
    id: "agent-ready",
    name: "FastBot",
    kind: "agent",
    agent_type: "runner",
  });
  const members = [mira, disabledUser, progAgent, unlinkedRunner, readyRunner].map((user) => ({
    user: { ...user, paused_at: null, programs: [], suggested_name: null },
    role: "member" as const,
    limited: false,
    project_ids: [],
    joined_at: 1,
  }));
  const loneRule: Automation = {
    ...rule,
    trigger: { on: "issue.created" },
    actions: [{ do: "start_agent", agent_id: "agent-prog" }],
  };
  mockApi({
    ...baseRoutes({
      "GET /workspaces/workspace-1/members": members,
      "GET /workspaces/workspace-1/people": [
        mira,
        disabledUser,
        progAgent,
        unlinkedRunner,
        readyRunner,
      ],
      "GET /workspaces/workspace-1/agents": [
        {
          id: "agent-unlinked",
          name: "IdleBot",
          owner_id: "user-1",
          owner_name: "Mira Stone",
          own: true,
          avatar_file_id: null,
          role: "member",
          paused_at: null,
          disabled_at: null,
          program: null,
          model: "",
          fallback_program: "",
          fallback_model: "",
          runner_id: null,
          runner_name: "",
          runner_online: false,
          projects: [],
          now: { kind: "no_runner" },
        },
        {
          id: "agent-ready",
          name: "FastBot",
          owner_id: "user-1",
          owner_name: "Mira Stone",
          own: true,
          avatar_file_id: null,
          role: "member",
          paused_at: null,
          disabled_at: null,
          program: null,
          model: "",
          fallback_program: "",
          fallback_model: "",
          runner_id: "r1",
          runner_name: "Box",
          runner_online: true,
          projects: [],
          now: { kind: "ready" },
        },
      ],
      "GET /projects/project-1/automations": [loneRule],
      "GET /projects/project-1/automations/rule-1": loneRule,
    }),
  });

  renderApp("/settings/w/acme/p/WEB/automations/rule-1");
  const agentSelect = await screen.findByRole("combobox", { name: "Agent" });
  // Lone action hides Move up / Move down / Remove action.
  expect(screen.queryByRole("button", { name: /Move action/ })).not.toBeInTheDocument();
  expect(screen.queryByRole("button", { name: /Remove action/ })).not.toBeInTheDocument();

  // Program agent is marked no runner and shows hint.
  expect(agentSelect).toHaveTextContent("Builder (no runner)");
  expect(
    screen.getByText("No runner paired — this will only assign the issue."),
  ).toBeInTheDocument();
  await userEvent.click(agentSelect);
  expect(await screen.findByRole("option", { name: "IdleBot (no runner)" })).toBeInTheDocument();
  expect(screen.getByRole("option", { name: "FastBot" })).toBeInTheDocument();
  expect(screen.queryByRole("option", { name: /Old User/ })).not.toBeInTheDocument();
  await userEvent.keyboard("{Escape}");

  // Adding a second action moves focus to the new action's kind select.
  await userEvent.click(screen.getByRole("button", { name: "Add action" }));
  const kind2 = await screen.findByRole("combobox", { name: "Action 2 type" });
  await waitFor(() => expect(kind2).toHaveFocus());

  // Moving action 2 up follows the moved action (now at index 1, Move up disabled -> focuses Move down).
  const moveUp2 = screen.getByRole("button", { name: "Move action 2 up" });
  await userEvent.click(moveUp2);
  await waitFor(() =>
    expect(screen.getByRole("button", { name: "Move action 1 down" })).toHaveFocus(),
  );

  // Reach the 10-action limit and verify the limit notice appears.
  const addBtn = screen.getByRole("button", { name: "Add action" });
  for (let i = 0; i < 8; i += 1) {
    await userEvent.click(addBtn);
  }
  expect(screen.getByText("Limit reached (10/10)")).toBeInTheDocument();
  expect(addBtn).toBeDisabled();
});

it("uses 24-hour time selectors with actor time zone and schedule repeat copy without Stop repeating", async () => {
  const bob = makeUser({ id: "user-2", name: "Bob" });
  const schedRule: Automation = {
    ...rule,
    trigger: { on: "schedule", every: "1w:mon", time: "14:05" },
    runs_as: "user-1",
    actions: [{ do: "create_issue", title: "Weekly check" }],
  };
  let currentRule = schedRule;
  mockApi({
    ...baseRoutes({
      "GET /me": makeAccount({ id: "user-1", name: "Mira Stone", time_zone: "Europe/Istanbul" }),
      "GET /workspaces/workspace-1/members": [
        {
          user: {
            ...makeUser({ id: "user-1" }),
            paused_at: null,
            programs: [],
            suggested_name: null,
          },
          role: "owner",
          limited: false,
          project_ids: [],
          joined_at: 1,
        },
        {
          user: { ...bob, paused_at: null, programs: [], suggested_name: null },
          role: "admin",
          limited: false,
          project_ids: [],
          joined_at: 1,
        },
      ],
      "GET /workspaces/workspace-1/people": [makeUser({ id: "user-1" }), bob],
      "GET /projects/project-1/automations": () => [currentRule],
      "GET /projects/project-1/automations/rule-1": () => currentRule,
    }),
  });

  const view = renderApp("/settings/w/acme/p/WEB/automations/rule-1");
  const hourSelect = await screen.findByRole("combobox", { name: "Hour" });
  const minuteSelect = screen.getByRole("combobox", { name: "Minute" });
  const timeGroup = screen.getByRole("group", { name: "Time" });
  expect(document.querySelector('input[type="time"]')).toBeNull();
  const timeHint = screen.getByText("In Mira Stone's time zone (Europe/Istanbul; default 09:00).");
  expect(timeGroup).toHaveAttribute("aria-describedby", timeHint.id);
  expect(hourSelect).toHaveAttribute("aria-describedby", timeHint.id);
  expect(minuteSelect).toHaveAttribute("aria-describedby", timeHint.id);

  // RepeatPicker shows schedule wording without issue copy or Stop repeating.
  await userEvent.click(screen.getByRole("button", { name: /Every week/ }));
  expect(await screen.findByText("Choose how often this automation runs.")).toBeInTheDocument();
  expect(screen.queryByText(/When this issue is done/)).not.toBeInTheDocument();
  expect(screen.queryByRole("button", { name: "Stop repeating" })).not.toBeInTheDocument();
  view.unmount();

  // Another user's rule without takeover shows that user's zone, not the viewer's own.
  currentRule = { ...schedRule, runs_as: "user-2", runs_as_time_zone: "Asia/Tokyo" };
  const otherView = renderApp("/settings/w/acme/p/WEB/automations/rule-1");
  expect(
    await screen.findByText("In Bob's time zone (Asia/Tokyo; default 09:00)."),
  ).toBeInTheDocument();
  expect(screen.queryByText(/Europe\/Istanbul/)).not.toBeInTheDocument();
  otherView.unmount();

  // When the other user's zone is unknown, only their name is shown.
  currentRule = { ...schedRule, runs_as: "user-2", runs_as_time_zone: null };
  renderApp("/settings/w/acme/p/WEB/automations/rule-1");
  expect(await screen.findByText("In Bob's time zone (default 09:00).")).toBeInTheDocument();
  expect(screen.queryByText(/Europe\/Istanbul/)).not.toBeInTheDocument();
});

it("shows next run in the automation's time zone even when the viewer's browser differs or edits are pending", async () => {
  mockBrowserZone("UTC");
  const bob = makeUser({ id: "user-2", name: "Bob" });
  const nextRunAt = Date.UTC(2027, 0, 4, 6, 0); // 09:00 Europe/Istanbul, 15:00 Asia/Tokyo
  let currentRule: Automation = {
    ...rule,
    trigger: { on: "schedule", every: "1w:mon", time: "09:00" },
    runs_as: "user-1",
    runs_as_time_zone: "Europe/Istanbul",
    next_run_at: nextRunAt,
    actions: [{ do: "create_issue", title: "Weekly check" }],
  };
  mockApi({
    ...baseRoutes({
      "GET /me": makeAccount({ id: "user-1", name: "Mira Stone", time_zone: "Europe/Istanbul" }),
      "GET /workspaces/workspace-1/members": [
        {
          user: {
            ...makeUser({ id: "user-1" }),
            paused_at: null,
            programs: [],
            suggested_name: null,
          },
          role: "owner",
          limited: false,
          project_ids: [],
          joined_at: 1,
        },
        {
          user: { ...bob, paused_at: null, programs: [], suggested_name: null },
          role: "admin",
          limited: false,
          project_ids: [],
          joined_at: 1,
        },
      ],
      "GET /workspaces/workspace-1/people": [makeUser({ id: "user-1" }), bob],
      "GET /projects/project-1/automations": () => [currentRule],
      "GET /projects/project-1/automations/rule-1": () => currentRule,
    }),
  });

  const first = renderApp("/settings/w/acme/p/WEB/automations/rule-1");
  const ownNext = await screen.findByText("Next run: Jan 4, 2027, 9:00 AM (Europe/Istanbul)");
  expect(ownNext).toHaveAttribute("title", "Jan 4, 2027, 9:00 AM (Europe/Istanbul)");
  first.unmount();

  currentRule = { ...currentRule, runs_as: "user-2", runs_as_time_zone: "Asia/Tokyo" };
  const second = renderApp("/settings/w/acme/p/WEB/automations/rule-1");
  const bobNext = await screen.findByText("Next run: Jan 4, 2027, 3:00 PM (Asia/Tokyo)");
  expect(bobNext).toHaveAttribute("title", "Jan 4, 2027, 3:00 PM (Asia/Tokyo)");
  // Editing the rule shifts the schedule hint to the caller's zone, while next_run_at keeps the stored schedule's zone.
  await userEvent.type(screen.getByLabelText("Title"), " updated");
  expect(
    screen.getByText("In Mira Stone's time zone (Europe/Istanbul; default 09:00)."),
  ).toBeInTheDocument();
  expect(screen.getByText("Next run: Jan 4, 2027, 3:00 PM (Asia/Tokyo)")).toBeInTheDocument();
  second.unmount();

  currentRule = { ...currentRule, runs_as_time_zone: "Mars/Olympus" };
  renderApp("/settings/w/acme/p/WEB/automations/rule-1");
  const fallbackText = formatDateTime(nextRunAt);
  const unknownNext = await screen.findByText(`Next run: ${fallbackText}`);
  expect(unknownNext).toHaveAttribute("title", fallbackText);
});

it("picks a linked issue by title and lets the user clear it", async () => {
  const linkRule: Automation = {
    ...rule,
    trigger: { on: "issue.created" },
    actions: [{ do: "link", kind: "relates", issue_id: "WEB-9" }],
  };
  mockApi({
    ...baseRoutes({
      "GET /issues/WEB-9": { id: "issue-9", key: "WEB-9", title: "Release checklist" },
      "GET /workspaces/workspace-1/issues": {
        items: [{ id: "issue-10", key: "WEB-10", title: "Smoke tests" }],
        total: 1,
      },
      "GET /projects/project-1/automations": [linkRule],
      "GET /projects/project-1/automations/rule-1": linkRule,
    }),
  });

  renderApp("/settings/w/acme/p/WEB/automations/rule-1");
  expect(await screen.findByText("Release checklist")).toBeInTheDocument();
  expect(screen.queryByPlaceholderText("WEB-1")).not.toBeInTheDocument();

  await userEvent.click(screen.getByRole("button", { name: "Issue: WEB-9 Release checklist" }));
  await userEvent.click(await screen.findByRole("option", { name: /WEB-10.*Smoke tests/ }));
  expect(screen.getByRole("button", { name: "Issue: WEB-10 Smoke tests" })).toBeInTheDocument();

  await userEvent.click(screen.getByRole("button", { name: "Clear" }));
  expect(screen.getByRole("button", { name: "Issue: Choose issue" })).toBeInTheDocument();
});

it("labels multi-select custom field trigger From/To as Removed/Added in edit and read-only views", async () => {
  const project = makeProjectDetail({
    fields: [
      {
        id: "cf-tags",
        project_id: "project-1",
        name: "Tags",
        type: "multi_select",
        options: ["Low", "Critical"],
        hidden_options: [],
        default_value: null,
        required: false,
        rank: "a",
      },
    ],
  });
  const multiRule: Automation = {
    ...rule,
    trigger: { on: "issue.changed", field: "field:cf-tags", from: ["Low"], to: ["Critical"] },
  };
  mockApi({
    ...baseRoutes({
      "GET /projects/project-1": project,
      "GET /projects/project-1/automations": [multiRule],
      "GET /projects/project-1/automations/rule-1": multiRule,
    }),
  });

  const view = renderApp("/settings/w/acme/p/WEB/automations/rule-1");
  expect(await screen.findByLabelText("Removed")).toBeInTheDocument();
  expect(screen.getByLabelText("Added")).toBeInTheDocument();
  view.unmount();

  mockApi({
    ...baseRoutes({
      "GET /projects/project-1": makeProjectDetail({ ...project, archived_at: 1 }),
      "GET /projects/project-1/automations": [multiRule],
      "GET /projects/project-1/automations/rule-1": multiRule,
    }),
  });
  renderApp("/settings/w/acme/p/WEB/automations/rule-1");
  expect(await screen.findByText("Removed")).toBeInTheDocument();
  expect(screen.getByText("Added")).toBeInTheDocument();
});

it("commits pending trigger numbers on direct Save, marks them dirty, and rejects ambiguous or non-decimal values", async () => {
  const project = makeProjectDetail({
    fields: [
      {
        id: "cf-score",
        project_id: "project-1",
        name: "Score",
        type: "number",
        options: [],
        hidden_options: [],
        default_value: null,
        required: false,
        rank: "a",
      },
    ],
  });
  const numRule: Automation = {
    ...rule,
    trigger: { on: "issue.changed", field: "field:cf-score" },
  };
  const calls = mockApi({
    ...baseRoutes({
      "GET /projects/project-1": project,
      "GET /projects/project-1/automations": [numRule],
      "GET /projects/project-1/automations/rule-1": numRule,
      "PATCH /projects/project-1/automations/rule-1": {
        ...numRule,
        trigger: { on: "issue.changed", field: "field:cf-score", to: ["5"] },
        revision: 2,
      },
      "POST /projects/project-1/automations/try": trialAnswer,
    }),
  });

  const view = renderApp("/settings/w/acme/p/WEB/automations/rule-1");
  const toInput = await screen.findByLabelText("To");

  // Typing a valid number without Enter/Add marks the form dirty before blur or leaving.
  await userEvent.type(toInput, "5");
  const unload = new Event("beforeunload", { cancelable: true });
  window.dispatchEvent(unload);
  expect(unload.defaultPrevented).toBe(true);

  await userEvent.click(
    within(screen.getByRole("navigation", { name: "Breadcrumb" })).getByRole("link", {
      name: "Automations",
    }),
  );
  const leaveDialog = await screen.findByRole("alertdialog", { name: "Leave without saving?" });
  await userEvent.click(within(leaveDialog).getByRole("button", { name: "Cancel" }));

  // Typing another number and clicking Save directly includes it without pressing Enter or Add.
  await userEvent.type(toInput, "7");
  await userEvent.click(screen.getByRole("button", { name: "Save" }));
  await waitFor(() => expect(calls.some((c) => c.method === "PATCH")).toBe(true));
  expect(calls.find((c) => c.method === "PATCH")?.body).toMatchObject({
    trigger: { field: "field:cf-score", to: ["5", "7"] },
  });

  // Invalid and ambiguous values show inline errors and stop Save and Try.
  const activeTo = screen.getByLabelText("To");
  for (const [bad, expected] of [
    ["0x10", "Enter a valid number."],
    ["1e5", "Enter a valid number."],
    ["1,000.5", "Enter a valid number."],
    ["1,000", "Enter a plain number without a thousands separator (for example 1000 or 1.5)."],
  ] as const) {
    const beforePatch = calls.filter((c) => c.method === "PATCH").length;
    const beforeTry = calls.filter((c) => c.path.endsWith("/try")).length;
    await userEvent.clear(activeTo);
    await userEvent.type(activeTo, bad);
    await userEvent.click(screen.getAllByRole("button", { name: "Try" })[0] as HTMLElement);
    expect(await screen.findByText(expected)).toBeInTheDocument();
    expect(activeTo).toHaveAttribute("aria-invalid", "true");
    await userEvent.click(screen.getByRole("button", { name: "Save" }));
    expect(calls.filter((c) => c.method === "PATCH")).toHaveLength(beforePatch);
    expect(calls.filter((c) => c.path.endsWith("/try"))).toHaveLength(beforeTry);
  }
  view.unmount();

  // Turkish locale also refuses ambiguous 1.500 instead of converting it to 1.5.
  try {
    setLocale("tr");
    mockApi({
      ...baseRoutes({
        "GET /me": makeAccount({ locale: "tr" }),
        "GET /projects/project-1": project,
        "GET /projects/project-1/automations": [numRule],
        "GET /projects/project-1/automations/rule-1": numRule,
      }),
    });
    renderApp("/settings/w/acme/p/WEB/automations/rule-1");
    const trTo = await screen.findByLabelText("Yeni değer");
    await userEvent.type(trTo, "1.500");
    await userEvent.click(screen.getByRole("button", { name: "Kaydet" }));
    expect(
      await screen.findByText("Binlik ayırıcı olmadan düz bir sayı gir (örneğin 1000 veya 1,5)."),
    ).toBeInTheDocument();
  } finally {
    setLocale("en");
  }
});

it("gives From and To user pickers unique ids and saves chosen person and Empty", async () => {
  const mira = makeUser({ id: "user-1", name: "Mira Stone" });
  const bob = makeUser({ id: "user-2", name: "Bob Jones" });
  const members = [mira, bob].map((user) => ({
    user: { ...user, paused_at: null, programs: [], suggested_name: null },
    role: "member" as const,
    limited: false,
    project_ids: [],
    joined_at: 1,
  }));
  const assigneeRule: Automation = {
    ...rule,
    trigger: { on: "issue.changed", field: "assignee_id" },
  };
  const calls = mockApi({
    ...baseRoutes({
      "GET /workspaces/workspace-1/members": members,
      "GET /workspaces/workspace-1/people": [mira, bob],
      "GET /projects/project-1/automations": [assigneeRule],
      "GET /projects/project-1/automations/rule-1": assigneeRule,
      "PATCH /projects/project-1/automations/rule-1": { ...assigneeRule, revision: 2 },
    }),
  });

  renderApp("/settings/w/acme/p/WEB/automations/rule-1");
  const fromBtn = await screen.findByLabelText("From");
  const toBtn = screen.getByLabelText("To");
  expect(fromBtn).not.toBe(toBtn);
  expect(fromBtn.id).not.toBe(toBtn.id);

  // Clicking label "From" focuses From; clicking label "To" focuses To.
  await userEvent.click(fromBtn);
  await userEvent.click(await screen.findByRole("option", { name: /Bob Jones/ }));
  await userEvent.keyboard("{Escape}");

  await userEvent.click(screen.getByText("To", { selector: "label" }));
  await userEvent.click(await screen.findByRole("option", { name: "Empty" }));
  await userEvent.keyboard("{Escape}");

  await userEvent.click(screen.getByRole("button", { name: "Save" }));
  await waitFor(() => expect(calls.some((c) => c.method === "PATCH")).toBe(true));
  expect(calls.find((c) => c.method === "PATCH")?.body).toMatchObject({
    trigger: { field: "assignee_id", from: ["user-2"], to: ["none"] },
  });
});

it("saves chosen date and Empty from trigger date pickers", async () => {
  const dateRule: Automation = {
    ...rule,
    trigger: { on: "issue.changed", field: "due_date" },
  };
  const calls = mockApi({
    ...baseRoutes({
      "GET /me": makeAccount({ time_zone: "UTC" }),
      "GET /projects/project-1/automations": [dateRule],
      "GET /projects/project-1/automations/rule-1": dateRule,
      "PATCH /projects/project-1/automations/rule-1": { ...dateRule, revision: 2 },
    }),
  });

  renderApp("/settings/w/acme/p/WEB/automations/rule-1");
  const fromBtn = await screen.findByLabelText("From");
  await userEvent.click(fromBtn);
  await userEvent.click(await screen.findByText("Today"));
  await userEvent.click(screen.getAllByRole("button", { name: "Empty" })[1] as HTMLElement);

  await userEvent.click(screen.getByRole("button", { name: "Save" }));
  await waitFor(() => expect(calls.some((c) => c.method === "PATCH")).toBe(true));
  const body = calls.find((c) => c.method === "PATCH")?.body as {
    trigger: { field: string; from?: string[]; to?: string[] };
  };
  expect(body.trigger.field).toBe("due_date");
  expect(body.trigger.from).toHaveLength(1);
  expect(body.trigger.from?.[0]).toMatch(/^\d{4}-\d{2}-\d{2}$/);
  expect(body.trigger.to).toEqual(["none"]);
});

it("uses the loaded parent issue key and title in the trigger chip remove button", async () => {
  const parentId = "01a2c400-0000-7000-8000-000000000001";
  const parentRule: Automation = {
    ...rule,
    trigger: { on: "issue.changed", field: "parent_id", from: [parentId] },
  };
  mockApi({
    ...baseRoutes({
      [`GET /issues/${parentId}`]: { id: parentId, key: "WEB-7", title: "Parent epic" },
      "GET /projects/project-1/automations": [parentRule],
      "GET /projects/project-1/automations/rule-1": parentRule,
    }),
  });

  renderApp("/settings/w/acme/p/WEB/automations/rule-1");
  expect(
    await screen.findByRole("button", { name: "Remove WEB-7 Parent epic" }),
  ).toBeInTheDocument();
  expect(screen.queryByRole("button", { name: `Remove ${parentId}` })).not.toBeInTheDocument();
});

it("shows stored q conditions verbatim with ! and commas in edit and read-only views", async () => {
  const searchRule: Automation = {
    ...rule,
    trigger: { on: "issue.created" },
    condition: { q: "!crash, a, a" },
  };
  mockApi({
    ...baseRoutes({
      "GET /projects/project-1/automations": [searchRule],
      "GET /projects/project-1/automations/rule-1": searchRule,
    }),
  });

  const view = renderApp("/settings/w/acme/p/WEB/automations/rule-1");
  expect(await screen.findByText("!crash, a, a")).toBeInTheDocument();
  expect(screen.queryByText("Is not")).not.toBeInTheDocument();
  view.unmount();

  mockApi({
    ...baseRoutes({
      "GET /projects/project-1": makeProjectDetail({ archived_at: 1 }),
      "GET /projects/project-1/automations": [searchRule],
      "GET /projects/project-1/automations/rule-1": searchRule,
    }),
  });
  renderApp("/settings/w/acme/p/WEB/automations/rule-1");
  expect(await screen.findByText("!crash, a, a")).toBeInTheDocument();
  expect(screen.queryByText("Is not")).not.toBeInTheDocument();
});

it("keeps pasted names over 80 characters and counts characters by code point", async () => {
  const calls = mockApi(
    baseRoutes({
      "PATCH /projects/project-1/automations/rule-1": { ...rule, revision: 2 },
    }),
  );
  renderApp("/settings/w/acme/p/WEB/automations/rule-1");
  const nameField = await screen.findByLabelText("Name");
  expect(nameField).not.toHaveAttribute("maxlength");

  const tooLong = "a".repeat(81);
  await userEvent.clear(nameField);
  await userEvent.paste(tooLong);
  expect(nameField).toHaveValue(tooLong);

  await userEvent.click(screen.getByRole("button", { name: "Save" }));
  expect(await screen.findByText("Name must be at most 80 characters.")).toBeInTheDocument();
  expect(calls.some((c) => c.method === "PATCH")).toBe(false);

  const eightyEmoji = "🚀".repeat(80);
  await userEvent.clear(nameField);
  await userEvent.paste(eightyEmoji);
  expect(nameField).toHaveValue(eightyEmoji);
  await waitFor(() =>
    expect(screen.queryByText("Name must be at most 80 characters.")).not.toBeInTheDocument(),
  );

  await userEvent.click(screen.getByRole("button", { name: "Save" }));
  await waitFor(() => expect(calls.some((c) => c.method === "PATCH")).toBe(true));
  expect(calls.find((c) => c.method === "PATCH")?.body).toMatchObject({ name: eightyEmoji });
});

it("shows translated refusals once in Turkish without raw English", async () => {
  await loadLocale("tr");
  setLocale("tr");
  mockApi({
    ...baseRoutes({}, "tr"),
    "POST /projects/project-1/automations": problem(
      400,
      "invalid",
      "Action 1: There is no issue to act on: a schedule needs a condition that finds some, and a release has none. Use create_issue or notify",
    ),
  });
  renderApp("/settings/w/acme/p/WEB/automations/new");
  const nameField = await screen.findByLabelText("Ad");
  await userEvent.type(nameField, "Yeni");
  await userEvent.type(screen.getByLabelText("Yorum metni"), "Merhaba");
  await userEvent.click(screen.getByRole("button", { name: "Oluştur" }));
  const alert = await screen.findByRole("alert");
  expect(alert.textContent).toBe(
    "Girdiklerini kontrol et: 1. işlem: Üzerinde çalışılacak issue yok: zamanlama için bir koşul gerekir, release'in ise issue'su yoktur. Issue oluştur ya da bildir",
  );
  expect(alert.textContent).not.toContain("There is no issue");
});

it("shows translated limit_reached refusal once in Turkish", async () => {
  await loadLocale("tr");
  setLocale("tr");
  mockApi({
    ...baseRoutes({}, "tr"),
    "POST /projects/project-1/automations": problem(
      409,
      "limit_reached",
      "A project can have at most 50 automations. Change or delete one that is off",
    ),
  });
  renderApp("/settings/w/acme/p/WEB/automations/new");
  const nameField = await screen.findByLabelText("Ad");
  await userEvent.type(nameField, "Yeni");
  await userEvent.type(screen.getByLabelText("Yorum metni"), "Merhaba");
  await userEvent.click(screen.getByRole("button", { name: "Oluştur" }));
  const alert = await screen.findByRole("alert");
  expect(alert.textContent).toBe(
    "Bir projede en fazla 50 otomasyon olabilir. Kapalı olanlardan birini değiştir ya da sil",
  );
  expect(alert.textContent).not.toContain("A project can have");
});

it("shows archived refusal once in Turkish without raw English", async () => {
  await loadLocale("tr");
  setLocale("tr");
  mockApi({
    ...baseRoutes({}, "tr"),
    "POST /projects/project-1/automations": problem(409, "archived", "The project is archived"),
  });
  renderApp("/settings/w/acme/p/WEB/automations/new");
  const nameField = await screen.findByLabelText("Ad");
  await userEvent.type(nameField, "Yeni");
  await userEvent.type(screen.getByLabelText("Yorum metni"), "Merhaba");
  await userEvent.click(screen.getByRole("button", { name: "Oluştur" }));
  const alert = await screen.findByRole("alert");
  expect(alert.textContent).toBe("Proje arşivlenmiş. Değiştirmek için arşivden çıkar.");
  expect(alert.textContent).not.toContain("The project is archived");
});

it("falls back to raw English only when a refusal has no Turkish translation", async () => {
  await loadLocale("tr");
  setLocale("tr");
  mockApi({
    ...baseRoutes({}, "tr"),
    "POST /projects/project-1/automations": problem(
      400,
      "invalid",
      "Some brand new server message",
    ),
  });
  renderApp("/settings/w/acme/p/WEB/automations/new");
  const nameField = await screen.findByLabelText("Ad");
  await userEvent.type(nameField, "Yeni");
  await userEvent.type(screen.getByLabelText("Yorum metni"), "Merhaba");
  await userEvent.click(screen.getByRole("button", { name: "Oluştur" }));
  const alert = await screen.findByRole("alert");
  expect(alert.textContent).toContain("Girdiğin bir değer geçerli değil.");
  expect(alert.textContent).toContain("Some brand new server message");
});

it.each([
  {
    locale: "en",
    code: "not_found",
    status: 404,
    detail: "Action 1: Not found, or you do not have access to it",
    expected: "Action 1: Not found, or you do not have access to it",
    nameLabel: "Name",
    textLabel: "Comment text",
    submitLabel: "Create",
  },
  {
    locale: "tr",
    code: "not_found",
    status: 404,
    detail: "Action 1: Not found, or you do not have access to it",
    expected: "1. işlem: Bulunamadı ya da erişim yetkin yok",
    nameLabel: "Ad",
    textLabel: "Yorum metni",
    submitLabel: "Oluştur",
  },
  {
    locale: "en",
    code: "forbidden",
    status: 403,
    detail: "Action 1: You are not allowed to start this agent",
    expected: "Action 1: You are not allowed to start this agent",
    nameLabel: "Name",
    textLabel: "Comment text",
    submitLabel: "Create",
  },
  {
    locale: "tr",
    code: "forbidden",
    status: 403,
    detail: "Action 1: You are not allowed to start this agent",
    expected: "1. işlem: Bu agent'ı başlatma yetkin yok",
    nameLabel: "Ad",
    textLabel: "Yorum metni",
    submitLabel: "Oluştur",
  },
  {
    locale: "en",
    code: "forbidden",
    status: 403,
    detail: "Action 2: You do not have permission to do this",
    expected: "Action 2: You do not have permission to do this",
    nameLabel: "Name",
    textLabel: "Comment text",
    submitLabel: "Create",
  },
  {
    locale: "tr",
    code: "forbidden",
    status: 403,
    detail: "Action 2: You do not have permission to do this",
    expected: "2. işlem: Bunu yapmak için yetkin yok",
    nameLabel: "Ad",
    textLabel: "Yorum metni",
    submitLabel: "Oluştur",
  },
] as const)(
  "shows $code refusal with action prefix once in $locale",
  async ({ locale, code, status, detail, expected, nameLabel, textLabel, submitLabel }) => {
    await loadLocale(locale);
    setLocale(locale);
    mockApi({
      ...baseRoutes({}, locale),
      "POST /projects/project-1/automations": problem(status, code, detail),
    });
    renderApp("/settings/w/acme/p/WEB/automations/new");
    const nameField = await screen.findByLabelText(nameLabel);
    await userEvent.type(nameField, "New");
    await userEvent.type(screen.getByLabelText(textLabel), "Hello");
    await userEvent.click(screen.getByRole("button", { name: submitLabel }));
    const alert = await screen.findByRole("alert");
    expect(alert.textContent).toBe(expected);
  },
);
