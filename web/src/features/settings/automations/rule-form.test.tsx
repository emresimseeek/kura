import { screen, waitFor } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { expect, it } from "vitest";
import type { Automation } from "@/api/types";
import {
  instance,
  makeAccount,
  makeProject,
  makeProjectDetail,
  makeWorkspace,
} from "@/test/fixtures";
import { mockApi, problem } from "@/test/mock-api";
import { renderApp } from "@/test/render";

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

function baseRoutes() {
  return {
    "GET /instance": instance,
    "GET /me": makeAccount(),
    "GET /me/notifications": { unread: 0, items: [] },
    "GET /workspaces": [makeWorkspace()],
    "GET /workspaces/workspace-1/projects": [makeProject()],
    "GET /projects/project-1": makeProjectDetail(),
    "GET /workspaces/workspace-1/labels": [],
    "GET /workspaces/workspace-1/members": [],
    "GET /projects/project-1/sprints": [],
    "GET /projects/project-1/releases": [],
    "GET /projects/project-1/automations": [rule],
    "GET /projects/project-1/automations/rule-1": rule,
    "GET /projects/project-1/automations/rule-1/runs": [],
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
