import { screen, waitFor } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import type { Notification } from "@/api/types";
import { setLocale } from "@/i18n";
import { formatBytes } from "@/lib/format";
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
  program: "claude code",
  detail: "Waiting: claude code is signed out on this runner",
});
const awayNotice = makeNotice("n-2", "runner.away", {
  runner_id: "r-1",
  runner: "laptop",
  jobs: 2,
});
const diskLowNotice = makeNotice("n-3", "runner.disk_low", {
  runner_id: "r-1",
  runner: "laptop",
});
const unpushedNotice = makeNotice("n-4", "runner.unpushed", {
  runner_id: "r-1",
  runner: "laptop",
  issue_key: "WEB-7",
  reason: "uncommitted changes",
  bytes: 2048,
});
const brainPendingNotice = makeNotice("n-5", "runner.brain_pending", {
  agent_id: "agent-1",
  change_id: "chg-1",
  title: "Prefer vitest",
  project_id: "project-1",
});
const allRunnerNotices: Notification[] = [
  signedOutNotice,
  awayNotice,
  diskLowNotice,
  unpushedNotice,
  brainPendingNotice,
];

function setupRoutes(notices: Notification[], locale: "en" | "tr" = "en") {
  return mockApi({
    "GET /instance": instance,
    "GET /me": makeAccount({ is_admin: false, locale }),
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
    "GET /runners": [],
    "GET /me/notifications": {
      unread: notices.length,
      unread_system: notices.length,
      items: notices,
    },
    "POST /me/notifications/read": undefined,
  });
}

afterEach(() => {
  setLocale("en");
});

describe("runner notices in Inbox and Home", () => {
  it("shows translated titles and details in Turkish for a non-admin", async () => {
    const unpushedCommitsNotice = makeNotice("n-6", "runner.unpushed", {
      runner_id: "r-1",
      runner: "laptop",
      issue_key: "WEB-8",
      reason: "unpushed commits",
      bytes: 4096,
    });
    setLocale("tr");
    setupRoutes([...allRunnerNotices, unpushedCommitsNotice], "tr");
    renderApp("/w/acme/inbox");

    expect(await screen.findByText("Bir runner'daki program çıkış yapmış")).toBeInTheDocument();
    expect(screen.getByText("laptop üzerinde Claude Code · Yeniden giriş yap")).toBeInTheDocument();
    expect(screen.getByText("Bir runner 15 dakikadır görünmüyor")).toBeInTheDocument();
    expect(screen.getByText("laptop · 2 açık job")).toBeInTheDocument();
    expect(screen.getByText("Bir runner'da disk alanı az")).toBeInTheDocument();
    expect(screen.getByText("laptop · Disk alanı aç")).toBeInTheDocument();
    expect(screen.getAllByText("Bir runner'daki iş push edilmemiş")).toHaveLength(2);
    expect(
      screen.getByText(`laptop · WEB-7 · Commit edilmemiş değişiklikler · ${formatBytes(2048)}`),
    ).toBeInTheDocument();
    expect(
      screen.getByText(`laptop · WEB-8 · Push edilmemiş commit'ler · ${formatBytes(4096)}`),
    ).toBeInTheDocument();
    expect(screen.getByText("Bir brain değişikliği onay bekliyor")).toBeInTheDocument();
    expect(screen.getByText("Prefer vitest")).toBeInTheDocument();
  });

  it("opens /settings/runners for non-admin clicks on runner notices in Inbox", async () => {
    const user = userEvent.setup();
    for (const notice of allRunnerNotices.slice(0, 4)) {
      const calls = setupRoutes([notice]);
      const { router, unmount } = renderApp("/w/acme/inbox");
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
      unmount();
    }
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

  it("routes runner and brain notices clicked from Home", async () => {
    const user = userEvent.setup();
    setupRoutes([diskLowNotice, brainPendingNotice]);
    const { router, unmount } = renderApp("/w/acme");

    await user.click(await screen.findByRole("button", { name: /Disk space is low on a runner/ }));
    await waitFor(() => expect(router.state.location.pathname).toBe("/settings/runners"));
    unmount();

    setupRoutes([brainPendingNotice]);
    const home = renderApp("/w/acme");
    await user.click(
      await screen.findByRole("button", { name: /A brain change waits for approval/ }),
    );
    await waitFor(() => {
      expect(home.router.state.location.pathname).toBe("/w/acme/p/WEB/agents");
      expect(home.router.state.location.search).toMatchObject({ agent: "agent-1", tab: "brain" });
    });
  });
});
