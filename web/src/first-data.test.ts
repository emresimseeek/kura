import { QueryClient } from "@tanstack/react-query";
import { keys } from "@/api/keys";
import { makeAccount, makeProject, makeProjectDetail, makeWorkspace } from "@/test/fixtures";
import { mockApi } from "@/test/mock-api";
import { savesData } from "./ahead";
import { dataAhead } from "./first-data";

describe("savesData", () => {
  afterEach(() => {
    vi.unstubAllGlobals();
  });

  it("skips ahead loading on saveData or slow connections", () => {
    for (const connection of [
      { saveData: true, effectiveType: "4g" },
      { effectiveType: "slow-2g" },
      { effectiveType: "2g" },
      { effectiveType: "3g" },
    ]) {
      vi.stubGlobal("navigator", { connection });
      expect(savesData()).toBe(true);
    }
    vi.stubGlobal("navigator", { connection: { saveData: false, effectiveType: "4g" } });
    expect(savesData()).toBe(false);
  });
});

describe("dataAhead", () => {
  it("skips large project and workspace issue lists", async () => {
    const workspace = makeWorkspace({ id: "w1", slug: "ws" });
    const project = makeProject({
      id: "p1",
      workspace_id: "w1",
      key: "OPS",
      sprints_enabled: false,
      issue_count: 4_200,
      done_count: 800,
    });
    const detail = makeProjectDetail({ ...project, space_id: "sp1" });
    const calls = mockApi({
      [`GET /projects/${project.id}/flow`]: { days: [] },
      [`GET /projects/${project.id}/usage`]: { runs: 0, total: {} },
      [`GET /workspaces/${workspace.id}/spaces`]: [],
      "GET /spaces/sp1/pages": [],
      [`GET /workspaces/${workspace.id}/home`]: {
        week_from: "2026-12-21",
        week_to: "2026-12-27",
        this_week: [],
        next: [],
        activity: [],
      },
      "GET /me/notifications": { items: [], unread: 0 },
      [`GET /workspaces/${workspace.id}/issues`]: { items: [], total: 4_200 },
    });
    const client = new QueryClient();
    client.setQueryData(keys.workspaces, [workspace]);
    client.setQueryData(keys.projects(workspace.id), [project]);
    client.setQueryData(keys.project(project.id), detail);
    await dataAhead(
      {
        client,
        account: makeAccount(),
        slug: workspace.slug,
        projectKey: project.key,
        onlyMissing: true,
      },
      async () => {},
    );
    expect(calls.some((call) => call.path.endsWith("/issues"))).toBe(false);
  });

  it("loads project and workspace lists ahead when they stay within 1,000 issues", async () => {
    const workspace = makeWorkspace({ id: "w2", slug: "ws2" });
    const project = makeProject({
      id: "p2",
      workspace_id: "w2",
      key: "APP",
      sprints_enabled: false,
      issue_count: 350,
      done_count: 70,
    });
    const detail = makeProjectDetail({ ...project, space_id: "sp2" });
    const calls = mockApi({
      [`GET /workspaces/${workspace.id}/issues`]: { items: [], total: 350 },
      [`GET /projects/${project.id}/flow`]: { days: [] },
      [`GET /projects/${project.id}/usage`]: { runs: 0, total: {} },
      [`GET /workspaces/${workspace.id}/spaces`]: [],
      "GET /spaces/sp2/pages": [],
      [`GET /workspaces/${workspace.id}/home`]: {
        week_from: "2026-12-21",
        week_to: "2026-12-27",
        this_week: [],
        next: [],
        activity: [],
      },
      "GET /me/notifications": { items: [], unread: 0 },
    });
    const client = new QueryClient();
    client.setQueryData(keys.workspaces, [workspace]);
    client.setQueryData(keys.projects(workspace.id), [project]);
    client.setQueryData(keys.project(project.id), detail);
    await dataAhead(
      {
        client,
        account: makeAccount(),
        slug: workspace.slug,
        projectKey: project.key,
        onlyMissing: true,
      },
      async () => {},
    );
    expect(calls.filter((call) => call.path.endsWith("/issues")).length).toBeGreaterThan(0);
    expect(
      calls.some(
        (call) =>
          call.path === "/me/notifications" &&
          call.query.workspace_id === workspace.id &&
          call.query.include_system === "true",
      ),
    ).toBe(true);
  });
});
