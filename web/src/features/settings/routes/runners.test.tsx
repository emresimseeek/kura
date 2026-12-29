import { screen, waitFor } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { expect, it } from "vitest";
import type { Runner } from "@/api/types";
import { instance, makeAccount, makeWorkspace } from "@/test/fixtures";
import { mockApi, problem } from "@/test/mock-api";
import { renderApp } from "@/test/render";

function makeRunner(overrides: Partial<Runner> = {}): Runner {
  const now = Date.now();
  return {
    id: "runner-1",
    name: "Studio Runner",
    version: "2.2.1",
    restart_due: false,
    platform: "linux/amd64",
    programs: {
      antigravity: {
        version: "1.6.4",
        signed_in: false,
        signed_out: true,
        detail: "run agy login",
        sandbox_ok: true,
      },
    },
    max_jobs: 2,
    build_places: 1,
    build_ready: false,
    browser_ready: false,
    paused_at: null,
    quiet_hours: { enabled: false, days: [], from: "01:00", to: "08:00" },
    in_quiet_hours: false,
    disk_used_bytes: 1024,
    disk_low: false,
    disk: {
      disk_limit_gb: null,
      worktree_days: null,
      build_disk_limit_gb: null,
      build_copy_hours: null,
      min_free_gb: null,
      defaults: {
        disk_limit_gb: 20,
        worktree_days: 3,
        build_disk_limit_gb: 15,
        build_copy_hours: 24,
        min_free_gb: 5,
      },
    },
    unpushed_worktrees: [],
    memory_bytes: 0,
    created_at: now - 3_600_000,
    last_seen_at: now,
    online: true,
    state: "online",
    running_jobs: 0,
    ...overrides,
  };
}

function setup(runner: Runner, checkHandler?: () => unknown) {
  let calls = 0;
  mockApi({
    "GET /instance": instance,
    "GET /me": makeAccount(),
    "GET /me/notifications": { unread: 0, items: [] },
    "GET /workspaces": [makeWorkspace({ role: "member" })],
    "GET /workspaces/workspace-1/projects": [],
    "GET /runners": [runner],
    "GET /runners/runner-1/builds": [],
    "GET /runners/runner-1/worktrees/actions": [],
    "POST /runners/runner-1/check": () => {
      calls += 1;
      if (checkHandler) return checkHandler();
      return {
        ...runner,
        check_request_id: "chk-1",
        check_requested_at: Date.now(),
      };
    },
  });
  renderApp("/settings/runners");
  return () => calls;
}

it("shows last checked time when reported and triggers Check again", async () => {
  const runner = makeRunner({ programs_checked_at: Date.now() - 5 * 60_000 });
  const getCalls = setup(runner);

  await screen.findByText("Studio Runner");
  expect(screen.getByText(/Last checked 5 minutes ago/i)).toBeInTheDocument();

  await userEvent.click(screen.getByRole("button", { name: "Check again" }));
  await waitFor(() => expect(getCalls()).toBe(1));
  expect(await screen.findByText("Check requested.")).toBeInTheDocument();
});

it("shows no last checked time when older runner omits it", async () => {
  setup(makeRunner({ programs_checked_at: undefined }));

  await screen.findByText("Studio Runner");
  expect(screen.queryByText(/Last checked/i)).not.toBeInTheDocument();
  expect(screen.getByRole("button", { name: "Check again" })).toBeEnabled();
});

it("disables Check again when the runner is offline", async () => {
  setup(makeRunner({ online: false, state: "offline" }));

  await screen.findByText("Studio Runner");
  expect(screen.getByRole("button", { name: "Check again" })).toBeDisabled();
  expect(screen.getByText("Start this runner to check its programs.")).toBeInTheDocument();
});

it("shows cooldown errors inline", async () => {
  setup(makeRunner({ programs_checked_at: Date.now() }), () =>
    problem(429, "rate_limited", "A program check was requested less than a minute ago."),
  );

  await screen.findByText("Studio Runner");
  await userEvent.click(screen.getByRole("button", { name: "Check again" }));
  expect(
    await screen.findByText(
      "A program check was requested less than a minute ago. Wait a minute and try again.",
    ),
  ).toBeInTheDocument();
});

it("shows finishing old process with version and singular job count", async () => {
  setup(
    makeRunner({
      version: "2.4.0",
      finishing: { version: "2.3.0", running_jobs: 1, last_seen_at: Date.now() },
    }),
  );
  await screen.findByText("Studio Runner");
  expect(screen.getByText("Old process (2.3.0) is finishing 1 job")).toBeInTheDocument();
});

it("shows finishing old process without version and plural job count", async () => {
  setup(
    makeRunner({
      version: "2.4.0",
      finishing: { version: "", running_jobs: 2, last_seen_at: Date.now() },
    }),
  );
  await screen.findByText("Studio Runner");
  expect(screen.getByText("Old process is finishing 2 jobs")).toBeInTheDocument();
});

it("hides finishing notice when no old process is finishing", async () => {
  setup(makeRunner({ finishing: undefined }));
  await screen.findByText("Studio Runner");
  expect(screen.queryByText(/Old process/i)).not.toBeInTheDocument();
});

it("shows total kept copy count and size under agent disk bar", async () => {
  setup(
    makeRunner({
      disk_runner_bytes: 4096,
      unpushed_worktrees: [
        { issue_key: "KUR-1", branch: "kura/kur-1", reason: "uncommitted changes", bytes: 2048 },
        { issue_key: "KUR-2", branch: "kura/kur-2", reason: "unpushed commits", bytes: 1024 },
      ],
    }),
  );
  await screen.findByText("Studio Runner");
  expect(
    screen.getByText(/Kept 2 copies \(3 kB\) — see Work not pushed below for why\./i),
  ).toBeInTheDocument();
});

it("marks kept copy total as capped at 50 entries", async () => {
  const unpushed = Array.from({ length: 50 }, (_, i) => ({
    issue_key: `KUR-${i + 1}`,
    branch: `kura/kur-${i + 1}`,
    reason: "unpushed commits",
    bytes: 1024,
  }));
  setup(makeRunner({ disk_runner_bytes: 102400, unpushed_worktrees: unpushed }));
  await screen.findByText("Studio Runner");
  expect(
    screen.getByText(/Kept at least 50 copies \(50 kB\) — see Work not pushed below for why\./i),
  ).toBeInTheDocument();
});
