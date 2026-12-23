import {
  createMemoryHistory,
  createRootRoute,
  createRouter,
  RouterProvider,
} from "@tanstack/react-router";
import { screen, within } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { vi } from "vitest";
import type { LiveIssuesProps } from "@/components/editor";
import {
  makeAccount,
  makeIssue,
  makeProject,
  makeProjectDetail,
  makeWorkspace,
} from "@/test/fixtures";
import { mockApi, problem } from "@/test/mock-api";
import { renderWithClient } from "@/test/render";
import { IssueBlock } from "./issue-block";
import { WikiContext } from "./space";

const workspace = makeWorkspace();
const project = makeProject();
const lists = `GET /workspaces/${workspace.id}/issues`;

const routes = {
  "GET /me": makeAccount(),
  [`GET /workspaces/${workspace.id}/projects`]: [project],
  [`GET /projects/${project.id}`]: makeProjectDetail(),
  [`GET /workspaces/${workspace.id}/labels`]: [],
  [`GET /workspaces/${workspace.id}/members`]: [],
  [`GET /workspaces/${workspace.id}/people`]: [],
};

/** Everything is on screen at once. */
class Near {
  readonly tell: IntersectionObserverCallback;
  constructor(tell: IntersectionObserverCallback) {
    this.tell = tell;
  }
  observe() {
    this.tell([{ isIntersecting: true } as IntersectionObserverEntry], this as never);
  }
  disconnect() {}
}

function show(props: Partial<LiveIssuesProps>) {
  vi.stubGlobal("IntersectionObserver", Near);
  const space = {
    spaceId: "s",
    workspaceId: workspace.id,
    slug: workspace.slug,
    canWrite: true,
    canManage: true,
    standardsOn: false,
  };
  const router = createRouter({
    routeTree: createRootRoute({
      component: () => (
        <WikiContext value={space}>
          <IssueBlock text="" isLive {...props} />
        </WikiContext>
      ),
    }),
    history: createMemoryHistory(),
  });
  // The router of the test has other routes than the app.
  return renderWithClient(<RouterProvider router={router as never} />);
}

it("shows the issues and a way to all of them", async () => {
  const issue = makeIssue({ title: "Login fails" });
  const calls = mockApi({ ...routes, [lists]: { items: [issue], total: 34 } });
  show({ text: `project_id: ${project.id}\ncategory: !done\nsort: due\nlimit: 1` });

  expect(await screen.findByRole("link", { name: /Login fails/ })).toBeVisible();
  const all = await screen.findByRole("link", { name: "Show all 34" });
  expect(all.getAttribute("href")).toContain(`/p/${project.key}/list?filters=category%3D%2521done`);
  expect(await screen.findByText(`${project.name}, Status is not Done`)).toBeVisible();
  expect(calls.find((call) => call.path.endsWith("/issues"))?.query).toEqual({
    project_id: project.id,
    category: "!done",
    sort: "due",
    limit: "1",
  });
  expect(screen.queryByRole("button")).toBeNull();
});

it("says that nothing was found, and that it looked in all projects", async () => {
  mockApi({ ...routes, [lists]: { items: [], total: 0 } });
  show({ text: "assignee_id: me" });
  expect(await screen.findByText("No issues")).toBeVisible();
  expect(await screen.findByText("All projects, Assignee is Me")).toBeVisible();
});

describe("a list over several projects", () => {
  const first = { ...project, sprints_enabled: true };
  const other = { ...first, id: "project-2", key: "ORB", name: "Orbit" };
  const planning = {
    ...routes,
    [`GET /workspaces/${workspace.id}/projects`]: [first, other],
    [lists]: { items: [], total: 0 },
    [`GET /projects/${project.id}/sprints`]: [{ id: "s1", name: "Sprint 7" }],
    [`GET /projects/${other.id}/sprints`]: [{ id: "s2", name: "Orbit week 3" }],
    [`GET /projects/${project.id}/releases`]: [{ state: "planned", id: "r1", name: "2.0" }],
    [`GET /projects/${other.id}/releases`]: [{ state: "planned", id: "r2", name: "Orbit 1.1" }],
  };

  it("names the sprints and releases of each of them", async () => {
    mockApi(planning);
    show({ text: "sprint_id: s1, s2\nrelease_id: !r2" });
    expect(
      await screen.findByText(
        "All projects, Sprint is Sprint 7, Orbit week 3, Releases is not Orbit 1.1",
      ),
    ).toBeVisible();
  });

  it("asks only the projects in which it looks, and nobody without need", async () => {
    const calls = mockApi(planning);
    show({ text: `project_id: !${project.id}\nsprint_id: active\nrelease_id: r2` });
    expect(await screen.findByText(/Releases is Orbit 1.1/)).toBeVisible();
    expect(calls.filter((call) => /sprints|releases/.test(call.path))).toMatchObject([
      { path: `/projects/${other.id}/releases` },
    ]);
  });

  it("does not show a list for a release that is gone", async () => {
    mockApi(planning);
    show({ text: "release_id: gone" });
    expect(await screen.findByText("This list shows something you cannot open.")).toBeVisible();
  });
});

it("names the line that cannot be read, shows the text and asks for nothing", async () => {
  const calls = mockApi(routes);
  show({ text: "limit: 5\n\ncolour: red" });
  expect(await screen.findByText(/line 3 is not a filter/)).toBeVisible();
  expect(screen.getByText(/colour: red/)).toBeVisible();
  expect(calls).toEqual([]);
});

it("names nothing that is hidden or gone", async () => {
  mockApi({ ...routes, [lists]: problem(404, "not_found") });
  show({ text: "project_id: secret" });
  expect(await screen.findByText("This list shows something you cannot open.")).toBeVisible();
  expect(screen.queryByText(/secret/)).toBeNull();
});

it("says so for a deleted label too, for which the server only finds nothing", async () => {
  mockApi({ ...routes, [lists]: { items: [], total: 0 } });
  show({ text: `project_id: ${project.id}\nlabel_id: gone` });
  expect(await screen.findByText("This list shows something you cannot open.")).toBeVisible();
  expect(screen.queryByText("No issues")).toBeNull();
});

it("shows only the text of a list that is one too many", async () => {
  const calls = mockApi(routes);
  show({ text: "limit: 5", isLive: false });
  expect(await screen.findByText("limit: 5")).toBeVisible();
  expect(calls).toEqual([]);
});

it("changes the filter in a dialog and writes the text", async () => {
  mockApi({ ...routes, [lists]: { items: [], total: 0 } });
  const edit = { change: vi.fn(), asText: vi.fn(), remove: vi.fn() };
  show({ text: `project_id: ${project.id}\ncategory: !done\nlimit: 10`, edit });
  const user = userEvent.setup();
  await user.click(await screen.findByRole("button", { name: "Actions for this list" }));
  await user.click(await screen.findByRole("menuitem", { name: "Change filter" }));
  const dialog = await screen.findByRole("dialog", { name: "Change filter" });
  // The project has a field of its own, and is no filter that nobody knows.
  expect(await within(dialog).findByRole("button", { name: "Status is not" })).toBeVisible();
  expect(within(dialog).queryByText("Unknown")).toBeNull();
  await user.click(await within(dialog).findByRole("button", { name: "Filter" }));
  expect(await screen.findAllByRole("option", { name: "Status" })).toHaveLength(1);
  await user.click(await screen.findByRole("option", { name: "Assignee" }));
  await user.click(await screen.findByRole("option", { name: "Me" }));
  await user.keyboard("{Escape}");
  await user.click(await within(dialog).findByRole("button", { name: "Apply" }));
  expect(edit.change).toHaveBeenCalledWith(
    `project_id: ${project.id}\ncategory: !done\nassignee_id: me\nlimit: 10`,
  );
});
