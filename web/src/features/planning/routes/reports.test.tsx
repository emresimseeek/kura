import { screen, waitFor, within } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import type { Flow, PullUsageReport, UsageReport } from "@/api/types";
import {
  instance,
  makeAccount,
  makeProject,
  makeProjectDetail,
  makeWorkspace,
} from "@/test/fixtures";
import { mockApi, problem } from "@/test/mock-api";
import { renderApp } from "@/test/render";

const start = "2026-01-12";
const flow: Flow = {
  from: start,
  weeks: [{ start, finished: 2, created: 3, seconds: null, is_open: true }],
  finished: 2,
  seconds: null,
  due: { kept: 0, total: 0 },
  statuses: [],
  unknown: 0,
};
const tokens = { input: 10, cache_write: 0, cache_read: 0, output: 5 };
const usage: UsageReport = {
  runs: 1,
  weeks: [{ start, runs: 1, ...tokens }],
  models: [],
  agents: [],
  epics: [],
};
const emptyPullUsage: PullUsageReport = {
  since: 1000,
  until: 2000,
  valid_from: "2026-12-28",
  valid_from_version: "2.5.4",
  older_jobs: 0,
  merged_pulls: 0,
  pulls: [],
  standalone: [],
  other_issues: [],
};

it("shows the other reports when the tokens fail, and asks again only when told to", async () => {
  let answer: () => unknown = () => problem(500, "internal");
  const calls = mockApi({
    "GET /instance": instance,
    "GET /me": makeAccount(),
    "GET /me/notifications": { unread: 0, items: [] },
    "GET /workspaces": [makeWorkspace()],
    "GET /workspaces/workspace-1/projects": [makeProject()],
    "GET /workspaces/workspace-1/members": [],
    "GET /projects/project-1": makeProjectDetail(),
    "GET /projects/project-1/flow": flow,
    "GET /projects/project-1/usage": () => answer(),
    "GET /projects/project-1/usage/pulls": emptyPullUsage,
  });
  renderApp("/w/acme/p/WEB/reports");
  const again = await screen.findByRole("button", { name: "Try again" });
  const asked = () => calls.filter((call) => call.path.endsWith("/usage")).length;
  const others = () => screen.getByRole("heading", { name: "Finished and created per week" });
  expect(screen.getByRole("heading", { name: "Tokens of agents" })).toBeVisible();
  expect(others()).toBeVisible();
  // The page asked for it before it was there, and then once more.
  const before = asked();

  let send = (_: unknown) => {};
  answer = () =>
    new Promise((resolve) => {
      send = resolve;
    });
  again.focus();
  await userEvent.keyboard("{Enter}");
  await waitFor(() => expect(again).toHaveAttribute("aria-disabled", "true"));
  expect(again, "it keeps its place while it waits").toHaveFocus();
  expect(others()).toBeVisible();

  send(usage);
  expect(await screen.findByRole("heading", { name: "By week" })).toBeVisible();
  expect(again).not.toBeInTheDocument();
  expect(asked()).toBe(before + 1);
});

it("shows per-merged-PR token usage separately per model and keeps standalone work apart", async () => {
  const report: PullUsageReport = {
    since: 1000,
    until: 2000,
    valid_from: "2026-12-28",
    valid_from_version: "2.5.4",
    older_jobs: 2,
    merged_pulls: 2,
    pulls: [
      {
        model: "opus",
        jobs: 6,
        input: 400,
        cache_write: 1000,
        cache_read: 6000,
        output: 200,
        per_pull: { jobs: 3, input: 200, cache_write: 500, cache_read: 3000, output: 100 },
        kinds: [
          {
            kind: "review",
            jobs: 4,
            input: 200,
            cache_write: 800,
            cache_read: 4000,
            output: 120,
            per_pull: { jobs: 2, input: 100, cache_write: 400, cache_read: 2000, output: 60 },
          },
          {
            kind: "merge",
            jobs: 2,
            input: 200,
            cache_write: 200,
            cache_read: 2000,
            output: 80,
            per_pull: { jobs: 1, input: 100, cache_write: 100, cache_read: 1000, output: 40 },
          },
        ],
      },
      {
        model: "helium",
        jobs: 2,
        input: 600,
        cache_write: 100,
        cache_read: 2000,
        output: 150,
        per_pull: { jobs: 1, input: 300, cache_write: 50, cache_read: 1000, output: 75 },
        kinds: [
          {
            kind: "build",
            jobs: 2,
            input: 600,
            cache_write: 100,
            cache_read: 2000,
            output: 150,
            per_pull: { jobs: 1, input: 300, cache_write: 50, cache_read: 1000, output: 75 },
          },
        ],
      },
    ],
    standalone: [
      {
        model: "opus",
        jobs: 4,
        input: 120,
        cache_write: 300,
        cache_read: 900,
        output: 45,
        kinds: [
          {
            kind: "lead_watch",
            jobs: 3,
            input: 90,
            cache_write: 300,
            cache_read: 900,
            output: 45,
          },
          {
            kind: "other",
            jobs: 1,
            input: 30,
            cache_write: 0,
            cache_read: 0,
            output: 0,
          },
        ],
      },
    ],
    other_issues: [],
  };
  const calls = mockApi({
    "GET /instance": instance,
    "GET /me": makeAccount(),
    "GET /me/notifications": { unread: 0, items: [] },
    "GET /workspaces": [makeWorkspace()],
    "GET /workspaces/workspace-1/projects": [makeProject()],
    "GET /workspaces/workspace-1/members": [],
    "GET /projects/project-1": makeProjectDetail(),
    "GET /projects/project-1/flow": flow,
    "GET /projects/project-1/usage": usage,
    "GET /projects/project-1/usage/pulls": report,
  });
  renderApp("/w/acme/p/WEB/reports");

  expect(
    await screen.findByRole("heading", { name: "Tokens per merged pull request" }),
  ).toBeVisible();
  expect(await screen.findByText("2 merged pull requests")).toBeVisible();
  expect(screen.getByText(/2 counted jobs started before/)).toBeVisible();
  expect(screen.getByRole("heading", { name: "Work without a pull request" })).toBeVisible();

  const tables = screen.getAllByRole("table");
  expect(tables).toHaveLength(3);
  expect(within(tables[0] as HTMLElement).getByText("Total for opus")).toBeVisible();
  expect(within(tables[0] as HTMLElement).getByText("Review")).toBeVisible();
  expect(within(tables[0] as HTMLElement).getByText("Merge")).toBeVisible();
  expect(within(tables[1] as HTMLElement).getByText("Total for helium")).toBeVisible();
  expect(within(tables[2] as HTMLElement).getByText("Watch of the lead")).toBeVisible();
  expect(within(tables[2] as HTMLElement).getByText("Other / unknown")).toBeVisible();
  expect(within(tables[2] as HTMLElement).getAllByText("90")).toHaveLength(1);
  expect(within(tables[2] as HTMLElement).getByText("Total for opus")).toBeVisible();
  expect(screen.getByText(/Other \/ unknown includes release jobs and interrupted/)).toBeVisible();

  const user = userEvent.setup();
  await user.click(screen.getByRole("combobox", { name: "Period" }));
  await user.click(await screen.findByRole("option", { name: "Last 30 days" }));
  await waitFor(() =>
    expect(
      calls.some(
        (call) =>
          call.path.endsWith("/usage/pulls") && Boolean(call.query.since && call.query.until),
      ),
    ).toBe(true),
  );

  // Invalid custom range (from > to, cleared date, or too long) shows inline alert,
  // hides cached 7-day tables, and does not fire an invalid request.
  await user.click(screen.getByRole("combobox", { name: "Period" }));
  await user.click(await screen.findByRole("option", { name: "Custom range" }));
  const fromInput = screen.getByLabelText("From");
  const toInput = screen.getByLabelText("To");
  const beforeInvalid = calls.filter((call) => call.path.endsWith("/usage/pulls")).length;
  await user.clear(toInput);
  expect(screen.getByRole("alert")).toHaveTextContent("Start date must be on or before end date.");
  expect(screen.queryAllByRole("table")).toHaveLength(0);
  expect(screen.queryByText("2 merged pull requests")).not.toBeInTheDocument();
  expect(calls.filter((call) => call.path.endsWith("/usage/pulls")).length).toBe(beforeInvalid);

  await user.clear(fromInput);
  await user.type(fromInput, "2026-12-30");
  await user.type(toInput, "2026-12-28");
  expect(screen.getByRole("alert")).toHaveTextContent("Start date must be on or before end date.");
  expect(screen.queryAllByRole("table")).toHaveLength(0);
  expect(screen.queryByText("2 merged pull requests")).not.toBeInTheDocument();
  expect(calls.filter((call) => call.path.endsWith("/usage/pulls")).length).toBe(beforeInvalid);

  await user.clear(fromInput);
  await user.type(fromInput, "2025-01-01");
  expect(screen.getByRole("alert")).toHaveTextContent("Choose a period of at most 366 days.");
  expect(screen.queryAllByRole("table")).toHaveLength(0);
  expect(calls.filter((call) => call.path.endsWith("/usage/pulls")).length).toBe(beforeInvalid);
});
