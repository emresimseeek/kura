import { screen, waitFor, within } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { afterEach, expect, it } from "vitest";
import type { Automation, AutomationTrial } from "@/api/types";
import { loadLocale, setLocale } from "@/i18n";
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
});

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
  const actionType = screen.getByRole("combobox", { name: "Then" });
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
  await userEvent.click(screen.getByRole("combobox", { name: "Then" }));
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

  const removeButtons = screen.getAllByRole("button", { name: "Remove action" });
  await userEvent.click(removeButtons[1] as HTMLElement);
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
  await userEvent.click(screen.getByRole("button", { name: /Priority: High/ }));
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

  await userEvent.click(screen.getByRole("combobox", { name: "Then" }));
  await userEvent.click(await screen.findByRole("option", { name: "Comment" }));
  await userEvent.type(screen.getByLabelText("Comment text"), "My temp comment");

  await userEvent.click(screen.getByRole("combobox", { name: "Then" }));
  await userEvent.click(await screen.findByRole("option", { name: "Create issue" }));
  expect(screen.getByLabelText("Title")).toHaveValue("Follow up bug");
  expect(screen.getByLabelText("Due in (days)")).toHaveValue("5");

  await userEvent.click(screen.getByRole("combobox", { name: "Then" }));
  await userEvent.click(await screen.findByRole("option", { name: "Comment" }));
  expect(screen.getByLabelText("Comment text")).toHaveValue("My temp comment");

  // Remove the second action and bring it back with Undo.
  const removeButtons = screen.getAllByRole("button", { name: "Remove action" });
  await userEvent.click(removeButtons[1] as HTMLElement);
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

  // Trigger with "By" set first, plus Notify and Create issue with padded title/numbers.
  await userEvent.click(screen.getByLabelText("By"));
  await userEvent.click(await screen.findByRole("option", { name: "People" }));
  await userEvent.click(screen.getByRole("button", { name: "Add action" }));
  await userEvent.click(screen.getAllByRole("combobox", { name: "Then" })[1] as HTMLElement);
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

it("rejects an incomplete time input on Try and Save instead of falling back to 09:00", async () => {
  const scheduleRule: Automation = {
    ...rule,
    trigger: { on: "schedule", every: "1d", time: "09:00" },
    condition: { priority: "high" },
    actions: [{ do: "comment", text: "Ping" }],
  };
  const calls = mockApi(
    baseRoutes({
      "GET /projects/project-1/automations": [scheduleRule],
      "GET /projects/project-1/automations/rule-1": scheduleRule,
      "POST /projects/project-1/automations/try": trialAnswer,
      "PATCH /projects/project-1/automations/rule-1": { ...scheduleRule, revision: 2 },
    }),
  );
  renderApp("/settings/w/acme/p/WEB/automations/rule-1");
  const timeInput = (await screen.findByLabelText("Time")) as HTMLInputElement;

  Object.defineProperty(timeInput, "validity", {
    configurable: true,
    get: () => ({ badInput: true }),
  });
  await userEvent.click(screen.getAllByRole("button", { name: "Try" })[0] as HTMLElement);
  expect(await screen.findByText("Enter a time like 09:00.")).toBeInTheDocument();
  expect(timeInput).toHaveAttribute("aria-invalid", "true");

  await userEvent.click(screen.getByRole("button", { name: "Save" }));
  expect(await screen.findByText("Enter a time like 09:00.")).toBeInTheDocument();
  expect(calls.some((c) => c.method === "POST" || c.method === "PATCH")).toBe(false);

  // A genuinely empty field clears the error and lets Save run (server defaults to 09:00).
  Object.defineProperty(timeInput, "validity", {
    configurable: true,
    get: () => ({ badInput: false }),
  });
  await userEvent.clear(timeInput);
  await waitFor(() =>
    expect(screen.queryByText("Enter a time like 09:00.")).not.toBeInTheDocument(),
  );
  await userEvent.click(screen.getByRole("button", { name: "Save" }));
  await waitFor(() => expect(calls.some((c) => c.method === "PATCH")).toBe(true));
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
