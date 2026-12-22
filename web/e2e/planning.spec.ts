import { readFile } from "node:fs/promises";
import type { Page } from "@playwright/test";
import { admin, slug } from "./env";
import { Api, expect, type Project, signedIn, signedOut, test } from "./test";

type Sprint = { name: string; state: string; issue_count: number; done_count: number };

const view = (project: Project, name: string) => `/w/${slug}/p/${project.key}/${name}`;

/** Where the bars of a list begin and end, each place once. */
const barsOf = (page: Page) =>
  page.getByRole("progressbar").evaluateAll((bars) => [
    ...new Set(
      bars.map((bar) => {
        const { left, right } = bar.getBoundingClientRect();
        return `${Math.round(left)} to ${Math.round(right)}`;
      }),
    ),
  ]);

test("keeps the progress of every sprint at one place", { tag: "@layout" }, async ({
  page,
  api,
}) => {
  const project = await api.createProject({ sprints_enabled: true });
  const long = "with a name that is much longer than what the others have to say";
  const sprints = ["One", `Two ${long}`, "Three"];
  for (const name of sprints) await api.post(`/projects/${project.id}/sprints`, { name });
  const [first] = await api.get<{ id: string }[]>(`/projects/${project.id}/sprints`);
  await api.post(`/sprints/${first?.id}/start`, {
    start_date: "2026-01-05",
    end_date: "2026-01-18",
  });
  for (const width of [1440, 1024, 375]) {
    await page.setViewportSize({ width, height: 900 });
    await page.goto(view(project, "sprints"));
    await expect(page.getByRole("progressbar")).toHaveCount(3);
    await expect.poll(async () => (await barsOf(page)).length).toBe(1);
  }
});

test("fills a release and releases it", async ({ page, api }) => {
  const project = await api.createProject();
  const { statuses } = await api.get<{ statuses: { id: string; category: string }[] }>(
    `/projects/${project.id}`,
  );
  const status_id = statuses.find((status) => status.category === "done")?.id;
  await api.createIssue(project, "Clean the grinder", { status_id });
  await api.createIssue(project, "Descale the machine", { status_id });
  const later = await api.createIssue(project, "Count the spoons", { status_id });
  const open = await api.createIssue(project, "Order cups");

  await page.goto(view(project, "releases"));
  // What is finished already is the next version. It only needs a name.
  await expect(page.getByLabel("Name of the version")).toHaveValue("v1.0.0");
  await expect(page.getByRole("button", { name: "Create v1.0.0 with 3 issues" })).toBeVisible();
  await page.getByRole("button", { name: `Leave ${later.key} out` }).click();
  await page.getByRole("button", { name: "Create v1.0.0 with 2 issues" }).click();
  await expect(
    page.getByRole("list", { name: "Finished", exact: true }).getByRole("listitem"),
  ).toHaveCount(2);
  await expect(page.getByText("1 finished issue is in no release")).toBeVisible();

  await page.getByRole("button", { name: "Add issues" }).click();
  const add = page.getByRole("dialog", { name: "Add issues to v1.0.0" });
  await add.getByRole("searchbox").fill("cups");
  await expect(add.getByRole("listitem")).toHaveCount(1);
  await add.getByRole("checkbox", { name: /Order cups/ }).click();
  await add.getByRole("button", { name: "Add 1 issue" }).click();
  await expect(page.getByRole("list", { name: "Open" }).getByRole("listitem")).toHaveCount(1);

  await page.getByRole("button", { name: "Release v1.0.0" }).click();
  const ship = page.getByRole("alertdialog", { name: "Release v1.0.0?" });
  await expect(ship.getByLabel("1 issue is still open. Where does it go?")).toBeVisible();
  await ship.getByRole("button", { name: "Release", exact: true }).click();
  await expect(
    page.getByRole("list", { name: "Released" }).getByRole("link", { name: "v1.0.0" }),
  ).toBeVisible();
  const releases = await api.get<object[]>(`/projects/${project.id}/releases`);
  expect(releases).toMatchObject([
    { state: "released", issue_count: 2, notes: expect.stringContaining("Clean the grinder") },
  ]);
  const left = await api.get<{ release_ids: string[] }>(`/issues/${open.id}`);
  expect(left.release_ids).toEqual([]);
});

test("says when somebody else plans the next release first", async ({ page, api }) => {
  const project = await api.createProject();
  await page.goto(view(project, "releases"));
  await page.getByLabel("Name of the version").fill("Spring edition");
  await api.post(`/projects/${project.id}/releases`, { name: "v1.0.0" });
  await expect(page.getByText("v1.0.0 was planned in the meantime")).toBeVisible();
  await expect(page.getByRole("button", { name: "Release v1.0.0" })).toBeVisible();
});

test("goes on with the keyboard after an issue left a release", async ({ page, api }) => {
  const project = await api.createProject();
  const first = await api.createIssue(project, "Order cups");
  const second = await api.createIssue(project, "Order spoons");
  const release = await api.post<{ id: string }>(`/projects/${project.id}/releases`, {
    name: "v1.0.0",
    add: [first.key, second.key],
  });
  await page.goto(view(project, `releases/${release.id}`));
  await page.getByRole("button", { name: `Take ${first.key} out` }).press("Enter");
  await expect(page.getByRole("link", { name: "Order spoons" })).toBeFocused();
  await page.getByRole("button", { name: `Take ${second.key} out` }).press("Enter");
  await expect(page.getByRole("button", { name: "Issues 0" })).toBeFocused();
});

test("changes and removes a sprint from its menu", async ({ page, api }) => {
  const project = await api.createProject({ sprints_enabled: true });
  await api.post(`/projects/${project.id}/sprints`, { name: "Sprint one" });
  await page.goto(view(project, "sprints"));
  await page.getByRole("button", { name: "Actions for Sprint one" }).click();
  await page.getByRole("menuitem", { name: "Edit" }).click();
  const edit = page.getByRole("dialog");
  await edit.getByLabel("Name").fill("Sprint 1");
  await edit.getByRole("button", { name: "Save sprint" }).click();
  await page.getByRole("button", { name: "Actions for Sprint 1" }).click();
  await page.getByRole("menuitem", { name: "Delete" }).click();
  await page.getByRole("alertdialog").getByRole("button", { name: "Delete" }).click();
  await expect(page.getByText("No sprints yet")).toBeVisible();
});

test("takes a sprint from planning to closing", async ({ page, api }) => {
  const project = await api.createProject({ sprints_enabled: true });
  const { statuses } = await api.get<{ statuses: { id: string; category: string }[] }>(
    `/projects/${project.id}`,
  );
  const done = await api.createIssue(project, "Clean the grinder", { estimate: 5 });
  await api.createIssue(project, "Descale the machine", { estimate: 3 });
  await api.post(`/projects/${project.id}/sprints`, {
    name: "Sprint one",
    start_date: "2026-01-05",
    end_date: "2026-01-18",
  });

  await page.goto(view(project, "backlog"));
  await page.getByLabel(`Select ${project.key}-1`).click();
  await page.getByLabel(`Select ${project.key}-2`).click();
  await page.getByRole("button", { name: "Sprint", exact: true }).click();
  await page.getByRole("option", { name: "Sprint one" }).click();
  const planned = page.getByRole("region", { name: "Sprint one" });
  await expect(planned.getByText("8 points")).toBeVisible();
  const sprints = () => api.get<Sprint[]>(`/projects/${project.id}/sprints`);
  await expect.poll(sprints).toMatchObject([{ issue_count: 2 }]);

  await page.goto(view(project, "sprints"));
  await page.getByRole("button", { name: "Start sprint" }).click();
  const start = page.getByRole("dialog", { name: "Start Sprint one" });
  await start.getByRole("button", { name: "Start sprint" }).click();
  await expect(page.getByRole("button", { name: "Close sprint" })).toBeVisible();

  await api.patch(`/issues/${done.id}`, {
    status_id: statuses.find((status) => status.category === "done")?.id,
  });
  await page.getByRole("button", { name: "Create sprint" }).click();
  const create = page.getByRole("dialog", { name: "Create sprint" });
  await create.getByLabel("Name").fill("Sprint two");
  await create.getByRole("button", { name: "Create sprint" }).click();
  await expect(page.getByText("Sprint two")).toBeVisible();
  await page.getByRole("button", { name: "Close sprint" }).click();
  const close = page.getByRole("alertdialog", { name: "Close Sprint one" });
  await close.getByRole("combobox", { name: "Move open issues to" }).click();
  await page.getByRole("option", { name: "Sprint two" }).click();
  await close.getByRole("button", { name: "Close sprint" }).click();
  await expect(page.getByRole("heading", { name: "Closed" })).toBeVisible();
  expect(await sprints()).toMatchObject([
    { name: "Sprint one", state: "closed", issue_count: 1, done_count: 1 },
    { name: "Sprint two", state: "planned", issue_count: 1, done_count: 0 },
  ]);

  await page.goto(view(project, "reports"));
  await expect(page.getByText("8 points at the start")).toBeVisible();
  const velocity = page.getByRole("region", { name: "Velocity" });
  await velocity.getByRole("button", { name: "Show as table" }).click();
  await expect(page.getByRole("row", { name: "Sprint one 8 5" })).toBeVisible();
});

test("exports a project and imports it again", async ({ page, api }) => {
  const project = await api.createProject();
  await api.createIssue(project, "Çekirdek siparişi");
  await api.post(`/spaces/${project.space_id}/pages`, { title: "Depo", body: "Raf A" });
  await page.goto(`/settings/w/${slug}/transfer`);
  await page.getByRole("main").getByRole("combobox", { name: "Project" }).click();
  await page.getByRole("option", { name: project.name }).click();
  const download = page.waitForEvent("download");
  await page.getByRole("link", { name: "JSON" }).click();
  const file = await (await download).path();

  await page.getByLabel("File", { exact: true }).setInputFiles({
    name: "project.json",
    mimeType: "application/json",
    buffer: await readFile(file),
  });
  await page.getByRole("button", { name: "Import file" }).click();
  await expect(page.getByText("Another project uses this key")).toBeVisible();
  const key = `X${project.key.slice(1)}`;
  await page.getByLabel("Project key").fill(key);
  await page.getByRole("button", { name: "Import file" }).click();
  await expect(page.getByText("1 issue imported")).toBeVisible();
  await page.getByRole("link", { name: `Open ${project.name}` }).click();
  await expect(page).toHaveURL(`/w/${slug}/p/${key}/list`);
  await expect(page.getByText("Çekirdek siparişi")).toBeVisible();
});

test("shows a public project without a session", async ({ api, browser }) => {
  const project = await api.createProject({ visibility: "public" });
  await api.createIssue(project, "Open on Sundays");
  const context = await browser.newContext({ storageState: signedOut });
  const visitor = await context.newPage();
  await visitor.goto(`/public/${project.id}`);
  await visitor.getByRole("link", { name: "Open on Sundays" }).click();
  await expect(
    visitor.getByRole("dialog").getByRole("heading", { name: "Open on Sundays" }),
  ).toBeVisible();
  await api.patch(`/projects/${project.id}`, { visibility: "workspace" });
  await visitor.reload();
  await expect(visitor.getByText("Open on Sundays")).toHaveCount(0);
  await context.close();
});

test("switches between the views of the inbox", async ({ page }) => {
  await page.goto(`/w/${slug}/inbox`);
  for (const name of ["Mentions", "All", "Unread", "Mentions", "Unread", "All"]) {
    const view = page.getByRole("radio", { name, exact: true });
    await view.click();
    await expect(view).toBeChecked();
  }
});

test.describe("in Turkish", () => {
  const texts = {
    "": "Ana sayfa",
    inbox: "Gelen kutusu",
    activity: "Hareketler",
    trash: "Çöp kutusu",
    "p/APP/calendar": "Takvim",
    "p/APP/timeline": "Zaman çizelgesi",
    "p/APP/reports": "Raporlar",
  };

  test("shows the screens in the language of the account", async ({ browser }) => {
    const page: Page = await signedIn(browser, "mara.ostrin@example.com");
    const api = new Api(page.request);
    await api.patch("/me", { locale: "tr" });
    for (const [path, title] of Object.entries(texts)) {
      await page.goto(`/w/${slug}/${path}`);
      await expect(page.getByRole("heading", { level: 1, name: title })).toBeVisible();
    }
    await expect(page.locator("html")).toHaveAttribute("lang", "tr");
    await api.patch("/me", { locale: "en" });
    await page.context().close();
  });
});

test("gives everybody a row in a week that several have work in", async ({ page, api }) => {
  const project = await api.createProject();
  const me = await api.get<{ id: string }>("/me");
  const today = "2026-01-14";
  await page.clock.setFixedTime(`${today}T12:00:00Z`);
  await api.createIssue(project, "Repair the roaster", { due_date: today, assignee_id: me.id });
  // What nobody has yet is no second person.
  await api.createIssue(project, "Order new cups", { due_date: today });
  await page.goto(view(project, "calendar"));
  await page.getByRole("radio", { name: "Week", exact: true }).click();
  await expect(page.getByRole("button", { name: /Repair the roaster/ })).toBeVisible();
  const row = (name: string) => page.getByRole("heading", { level: 3, name });
  await expect(page.getByRole("button", { name: /Order new cups/ })).toBeVisible();
  await expect(row(admin.name)).toHaveCount(0);
  const { user: helper } = await api.post<{ user: { id: string } }>(
    `/workspaces/${await api.workspaceId()}/agents`,
    { name: `Helper ${project.key}` },
  );
  await api.createIssue(project, "Clean the grinder", { due_date: today, assignee_id: helper.id });
  await page.reload();
  await expect(row(admin.name)).toBeVisible();
  await expect(row(`Helper ${project.key}`)).toBeVisible();
  await expect(row("Unassigned")).toBeVisible();
  // The icon of the filter says that one is in use.
  await page.goto(`${view(project, "calendar")}?filters=priority%3Dhigh`);
  await expect(page.getByRole("button", { name: "Filter, 1 in use" })).toBeVisible();
  await expect(row("Unassigned")).toHaveCount(0);
});

test("shows finished issues on the timeline only when asked", async ({ page, api }) => {
  const project = await api.createProject();
  const { statuses } = await api.get<{ statuses: { id: string; category: string }[] }>(
    `/projects/${project.id}`,
  );
  const done = statuses.find((status) => status.category === "done");
  const today = "2026-01-14";
  await page.clock.setFixedTime(`${today}T12:00:00Z`);
  await api.createIssue(project, "Still roasting", { due_date: today });
  await api.createIssue(project, "Already roasted", { due_date: today, status_id: done?.id });
  await page.goto(view(project, "timeline"));
  const bar = (title: string) => page.getByRole("button", { name: `${title}, ` });
  await expect(bar("Still roasting")).toBeVisible();
  await expect(bar("Already roasted")).toHaveCount(0);
  // The month in view keeps its name, although its first day is out of sight.
  await expect(page.getByText("January 2026", { exact: true }).first()).toBeInViewport();
  await page.getByRole("button", { name: "Display" }).click();
  await page.getByRole("menuitemcheckbox", { name: "Show completed" }).click();
  await page.keyboard.press("Escape");
  await expect(bar("Already roasted")).toBeVisible();
  await page.reload();
  await expect(bar("Already roasted")).toBeVisible();
});
