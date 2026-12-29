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
});
