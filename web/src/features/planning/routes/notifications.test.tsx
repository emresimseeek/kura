import { screen, waitFor, within } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import type { Notification } from "@/api/types";
import {
  instance,
  makeAccount,
  makeProject,
  makeProjectDetail,
  makeWorkspace,
} from "@/test/fixtures";
import { mockApi, problem } from "@/test/mock-api";
import { renderApp } from "@/test/render";

const now = Date.UTC(2026, 0, 15, 9);

function makeNotice(id: string, kind: string, details: Notification["details"]): Notification {
  return {
    id,
    event: {
      id,
      workspace_id: "",
      project_id: null,
      issue_id: null,
      page_id: null,
      actor_id: null,
      via: "system",
      kind,
      field: "",
      old_value: null,
      new_value: null,
      created_at: now,
    },
    actor: null,
    title: "English server fallback",
    read_at: null,
    created_at: now,
    details,
  };
}

const signedOutNotice = makeNotice("n-1", "runner.signed_out", {
  runner_id: "r-1",
  runner: "laptop",
  program: "codex",
  detail: "Waiting: codex is signed out on this runner",
});
const diskLowNotice = makeNotice("n-3", "runner.disk_low", {
  runner_id: "r-1",
  runner: "laptop",
});
const brainPendingNotice = makeNotice("n-5", "runner.brain_pending", {
  agent_id: "agent-1",
  change_id: "chg-1",
  title: "Prefer vitest",
  project_id: "project-1",
});

function setupRoutes(notices: Notification[]) {
  return mockApi({
    "GET /instance": instance,
    "GET /me": makeAccount({ is_admin: false, locale: "en" }),
    "GET /workspaces": [
      makeWorkspace(),
      makeWorkspace({ id: "workspace-2", slug: "ops", name: "Ops" }),
    ],
    "GET /workspaces/workspace-1/projects": [makeProject()],
    "GET /workspaces/workspace-1/members": [],
    "GET /workspaces/workspace-1/home": {
      week_from: "2026-01-12",
      week_to: "2026-01-18",
      this_week: [],
      next: [],
      activity: [],
    },
    "GET /workspaces/workspace-1/issues": { items: [], total: 0 },
    "GET /projects/project-1": makeProjectDetail(),
    "GET /projects/project-1/teams": [],
    "GET /projects/project-1/team": [],
    "GET /projects/project-1/talks": [],
    "GET /projects/project-1/proposals": [],
    "GET /projects/project-2": makeProjectDetail({
      id: "project-2",
      workspace_id: "workspace-2",
      key: "OPS",
      name: "Ops",
    }),
    "GET /projects/project-gone": problem(404, "not_found"),
    "GET /reports": [
      {
        number: 1,
        code: "R-1",
        kind: "broken",
        title: "Filter resets on reload",
        state: "in_progress",
        reason: "",
        version: "",
        open_question: "Which filter was selected?",
        created_at: now,
        updated_at: now,
      },
    ],
    "GET /runners": [],
    "GET /me/notifications": {
      unread: notices.length,
      unread_system: notices.length,
      items: notices,
    },
    "POST /me/notifications/read": undefined,
  });
}

describe("runner notices in Inbox and Home", () => {
  it("opens /settings/runners for non-admin clicks on runner notices in Inbox", async () => {
    const user = userEvent.setup();
    const notice = signedOutNotice;
    const calls = setupRoutes([notice]);
    const { router } = renderApp("/w/acme/inbox");
    const row = await screen.findByRole("button", { name: /laptop/ });
    await user.click(row);
    await waitFor(() => expect(router.state.location.pathname).toBe("/settings/runners"));
    expect(await screen.findByRole("heading", { name: "Runners" })).toBeInTheDocument();
    expect(
      calls.some(
        (call) =>
          call.method === "POST" &&
          call.path === "/me/notifications/read" &&
          JSON.stringify(call.body) === JSON.stringify({ ids: [notice.id] }),
      ),
    ).toBe(true);
  });

  it("opens the project Agents brain tab for runner.brain_pending in the current workspace", async () => {
    const user = userEvent.setup();
    setupRoutes([brainPendingNotice]);
    const { router } = renderApp("/w/acme/inbox");

    await user.click(await screen.findByRole("button", { name: /Prefer vitest/ }));
    await waitFor(() => {
      expect(router.state.location.pathname).toBe("/w/acme/p/WEB/agents");
      expect(router.state.location.search).toMatchObject({ agent: "agent-1", tab: "brain" });
    });
  });

  it("loads a project from another workspace for runner.brain_pending", async () => {
    const user = userEvent.setup();
    setupRoutes([
      makeNotice("n-other", "runner.brain_pending", {
        agent_id: "agent-2",
        change_id: "chg-2",
        title: "Use pnpm",
        project_id: "project-2",
      }),
    ]);
    const { router } = renderApp("/w/acme/inbox");

    await user.click(await screen.findByRole("button", { name: /Use pnpm/ }));
    await waitFor(() => {
      expect(router.state.location.pathname).toBe("/w/ops/p/OPS/agents");
      expect(router.state.location.search).toMatchObject({ agent: "agent-2", tab: "brain" });
    });
  });

  it("falls back to /settings/runners when runner.brain_pending has no accessible project", async () => {
    const user = userEvent.setup();
    for (const projectId of [undefined, "project-gone"]) {
      setupRoutes([
        makeNotice("n-fallback", "runner.brain_pending", {
          agent_id: "agent-1",
          change_id: "chg-1",
          title: "Standalone note",
          project_id: projectId,
        }),
      ]);
      const { router, unmount } = renderApp("/w/acme/inbox");
      await user.click(await screen.findByRole("button", { name: /Standalone note/ }));
      await waitFor(() => expect(router.state.location.pathname).toBe("/settings/runners"));
      unmount();
    }
  });

  it("routes runner notices clicked from Home", async () => {
    const user = userEvent.setup();
    setupRoutes([diskLowNotice]);
    const { router } = renderApp("/w/acme");

    await user.click(await screen.findByRole("button", { name: /Disk space is low on a runner/ }));
    await waitFor(() => expect(router.state.location.pathname).toBe("/settings/runners"));
  });

  it("opens the Report to Kura dialog for a non-admin clicking a report.question notice", async () => {
    const user = userEvent.setup();
    const notice = makeNotice("n-report-1", "report.question", {
      code: "R-1",
      title: "Filter resets on reload",
      state: "in_progress",
      question: "Which filter was selected?",
    });
    const calls = setupRoutes([notice]);
    const { router } = renderApp("/w/acme/inbox");

    await user.click(await screen.findByRole("button", { name: /Filter resets on reload/ }));
    const dialog = within(await screen.findByRole("dialog", { name: "Report to Kura" }));
    expect(await dialog.findByText("Which filter was selected?")).toBeInTheDocument();
    expect(dialog.getByLabelText("Your answer")).toBeInTheDocument();
    expect(router.state.location.pathname).toBe("/w/acme/inbox");
    expect(
      calls.some(
        (call) =>
          call.method === "POST" &&
          call.path === "/me/notifications/read" &&
          JSON.stringify(call.body) === JSON.stringify({ ids: [notice.id] }),
      ),
    ).toBe(true);
  });

  it("asks the server for unread and mentions when switching inbox views", async () => {
    const user = userEvent.setup();
    const calls = setupRoutes([]);
    renderApp("/w/acme/inbox");

    const unread = await screen.findByRole("radio", { name: "Unread" });
    const mentions = screen.getByRole("radio", { name: "Mentions" });
    const listCalls = () =>
      calls.filter((call) => call.path === "/me/notifications" && call.query.limit !== "1");

    await waitFor(() => expect(listCalls().length).toBeGreaterThan(0));
    expect(listCalls().every((call) => !call.query.unread && !call.query.kind)).toBe(true);

    const beforeUnread = listCalls().length;
    await user.click(unread);
    expect(unread).toBeChecked();
    await waitFor(() =>
      expect(
        listCalls()
          .slice(beforeUnread)
          .some((call) => call.query.unread === "true" && !call.query.kind),
      ).toBe(true),
    );

    const beforeMentions = listCalls().length;
    await user.click(mentions);
    expect(mentions).toBeChecked();
    await waitFor(() =>
      expect(
        listCalls()
          .slice(beforeMentions)
          .some((call) => call.query.kind === "mentioned" && !call.query.unread),
      ).toBe(true),
    );
  });

  it("opens the specific automation page from automation inbox notifications", async () => {
    const user = userEvent.setup();
    const stopped: Notification = {
      id: "n-auto-1",
      event: {
        id: "e-auto-1",
        workspace_id: "workspace-1",
        project_id: "project-1",
        issue_id: null,
        page_id: null,
        actor_id: null,
        via: "system",
        kind: "automation.stopped",
        field: "",
        old_value: "Triage",
        new_value: "5 runs in a row failed (last: boom)",
        created_at: now,
      },
      actor: null,
      title: "Web",
      key: "WEB",
      read_at: null,
      created_at: now,
      automation_id: "rule-1",
    };
    const otherWorkspaceChanged: Notification = {
      id: "n-auto-2",
      event: {
        id: "e-auto-2",
        workspace_id: "workspace-2",
        project_id: "project-2",
        issue_id: null,
        page_id: null,
        actor_id: null,
        via: "web",
        kind: "automation.changed",
        field: "",
        old_value: null,
        new_value: "Nightly",
        created_at: now,
      },
      actor: null,
      title: "Ops",
      key: "OPS",
      read_at: null,
      created_at: now,
      automation_id: "rule-2",
    };
    const legacyStopped: Notification = {
      ...stopped,
      id: "n-auto-3",
      event: { ...stopped.event, id: "e-auto-3", old_value: "Legacy" },
      automation_id: undefined,
    };

    const ruleBase = {
      enabled: false,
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
      created_at: now,
      updated_at: now,
    };
    mockApi({
      "GET /instance": instance,
      "GET /me": makeAccount({ is_admin: false, locale: "en" }),
      "GET /workspaces": [
        makeWorkspace(),
        makeWorkspace({ id: "workspace-2", slug: "ops", name: "Ops" }),
      ],
      "GET /workspaces/workspace-1/projects": [makeProject()],
      "GET /workspaces/workspace-1/members": [],
      "GET /workspaces/workspace-1/people": [],
      "GET /workspaces/workspace-1/labels": [],
      "GET /workspaces/workspace-2/projects": [
        makeProject({ id: "project-2", workspace_id: "workspace-2", key: "OPS", name: "Ops" }),
      ],
      "GET /workspaces/workspace-2/members": [],
      "GET /workspaces/workspace-2/people": [],
      "GET /workspaces/workspace-2/labels": [],
      "GET /projects/project-1": makeProjectDetail(),
      "GET /projects/project-1/sprints": [],
      "GET /projects/project-1/releases": [],
      "GET /projects/project-1/automations": [
        { ...ruleBase, id: "rule-1", project_id: "project-1", name: "Triage" },
      ],
      "GET /projects/project-1/automations/rule-1": {
        ...ruleBase,
        id: "rule-1",
        project_id: "project-1",
        name: "Triage",
      },
      "GET /projects/project-1/automations/rule-1/runs": [],
      "GET /projects/project-2": makeProjectDetail({
        id: "project-2",
        workspace_id: "workspace-2",
        key: "OPS",
        name: "Ops",
      }),
      "GET /projects/project-2/sprints": [],
      "GET /projects/project-2/releases": [],
      "GET /projects/project-2/automations": [
        { ...ruleBase, id: "rule-2", project_id: "project-2", name: "Nightly" },
      ],
      "GET /projects/project-2/automations/rule-2": {
        ...ruleBase,
        id: "rule-2",
        project_id: "project-2",
        name: "Nightly",
      },
      "GET /projects/project-2/automations/rule-2/runs": [],
      "GET /me/notifications": {
        unread: 3,
        unread_system: 0,
        items: [stopped, otherWorkspaceChanged, legacyStopped],
      },
      "POST /me/notifications/read": undefined,
    });

    const first = renderApp("/w/acme/inbox");
    await user.click(await screen.findByRole("button", { name: /"Triage" stopped/ }));
    await waitFor(() =>
      expect(first.router.state.location.pathname).toBe(
        "/settings/w/acme/p/WEB/automations/rule-1",
      ),
    );
    first.unmount();

    const second = renderApp("/w/acme/inbox");
    await user.click(await screen.findByRole("button", { name: /changed automation "Nightly"/ }));
    await waitFor(() =>
      expect(second.router.state.location.pathname).toBe(
        "/settings/w/ops/p/OPS/automations/rule-2",
      ),
    );
    second.unmount();

    const third = renderApp("/w/acme/inbox");
    await user.click(await screen.findByRole("button", { name: /"Legacy" stopped/ }));
    await waitFor(() =>
      expect(third.router.state.location.pathname).toBe("/settings/w/acme/p/WEB/automations"),
    );
  });
});
