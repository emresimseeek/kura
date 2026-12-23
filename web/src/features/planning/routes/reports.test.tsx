import { screen, waitFor } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import type { Flow, UsageReport } from "@/api/types";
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
  reported: 1,
  weeks: [{ start, runs: 1, reported: 1, ...tokens }],
  models: [],
  agents: [],
  epics: [],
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
