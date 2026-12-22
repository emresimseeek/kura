import { readFile } from "node:fs/promises";
import type { Page } from "@playwright/test";
import { admin, member, slug } from "./env";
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

test("keeps the progress of every sprint and release at one place", async ({ page, api }) => {
  const project = await api.createProject({ sprints_enabled: true });
  const long = "with a name that is much longer than what the others have to say";
  const sprints = ["One", `Two ${long}`, "Three"];
  for (const name of sprints) await api.post(`/projects/${project.id}/sprints`, { name });
  const [first] = await api.get<{ id: string }[]>(`/projects/${project.id}/sprints`);
  await api.post(`/sprints/${first?.id}/start`, {
    start_date: "2026-01-05",
    end_date: "2026-01-18",
  });
  await api.post(`/projects/${project.id}/releases`, { name: "1.0", release_date: "2026-01-05" });
  await api.post(`/projects/${project.id}/releases`, { name: `2.0 ${long}` });
  for (const width of [1440, 1024, 375]) {
    await page.setViewportSize({ width, height: 900 });
    await page.goto(view(project, "sprints"));
    await expect(page.getByRole("progressbar")).toHaveCount(3);
    expect(await barsOf(page)).toHaveLength(1);
    await page.goto(view(project, "releases"));
    if (width === 375) {
      // The columns are words below the name there.
      await expect(page.getByText("0 of 0 done").filter({ visible: true })).toHaveCount(2);
    } else {
      await expect(page.getByRole("progressbar")).toHaveCount(2);
      expect(await barsOf(page)).toHaveLength(1);
    }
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
  const open = await api.createIssue(project, "Order cups");

  await page.goto(view(project, "releases"));
  await expect(page.getByText("A release is a version you ship")).toBeVisible();
  await page.getByRole("button", { name: "Create release" }).click();
  const create = page.getByRole("dialog", { name: "Create release" });
  await create.getByLabel("Name").fill("v1.0.0");
  await create.getByRole("button", { name: "Create release" }).click();
  await expect(page.getByRole("heading", { level: 1, name: "v1.0.0" })).toBeVisible();

  await page.getByRole("button", { name: "Add issues" }).click();
  const add = page.getByRole("dialog", { name: "Add issues to v1.0.0" });
  await add.getByRole("searchbox").fill("cups");
  await expect(add.getByRole("listitem")).toHaveCount(1);
  await add.getByRole("checkbox", { name: /Order cups/ }).click();
  await add.getByRole("button", { name: "Add 1 issue" }).click();
  await page.getByRole("button", { name: "Add finished issues (2)" }).click();
  await page.getByRole("alertdialog").getByRole("button", { name: "Add 2 issues" }).click();
  await expect(page.getByRole("list", { name: "Done" }).getByRole("listitem")).toHaveCount(2);

  await page.getByRole("button", { name: "Release", exact: true }).click();
  const ship = page.getByRole("alertdialog", { name: "Release v1.0.0?" });
  await expect(ship.getByLabel("1 issue is still open. Where does it go?")).toBeVisible();
  await ship.getByRole("button", { name: "Release", exact: true }).click();
  await expect(page.getByText("Finished issues no longer join it")).toBeVisible();
  const releases = await api.get<object[]>(`/projects/${project.id}/releases`);
  expect(releases).toMatchObject([
    { state: "released", issue_count: 2, notes: expect.stringContaining("Clean the grinder") },
  ]);
  const left = await api.get<{ release_ids: string[] }>(`/issues/${open.id}`);
  expect(left.release_ids).toEqual([]);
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

  await page.goto(view(project, "sprints"));
  await page.getByRole("button", { name: "Create sprint" }).click();
  const create = page.getByRole("dialog", { name: "Create sprint" });
  await create.getByLabel("Name").fill("Sprint one");
  await create.getByRole("button", { name: "Create sprint" }).click();
  await expect(page.getByText("Sprint one")).toBeVisible();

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
  await start.getByRole("button", { name: "Start date" }).click();
  await page
    .getByRole("button", { name: /^Today Mon|^Today/ })
    .last()
    .click();
  await start.getByRole("button", { name: "End date" }).click();
  await expect(page.getByRole("dialog", { name: "Start date" })).toHaveCount(0);
  await page
    .getByRole("dialog", { name: "End date" })
    .getByRole("button", { name: /^In two weeks/ })
    .click();
  await start.getByRole("button", { name: "Start sprint" }).click();
  await expect(page.getByRole("button", { name: "Close sprint" })).toBeVisible();

  await api.patch(`/issues/${done.id}`, {
    status_id: statuses.find((status) => status.category === "done")?.id,
  });
  await api.post(`/projects/${project.id}/sprints`, { name: "Sprint two" });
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
  await page.getByRole("button", { name: "Show as table" }).last().click();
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

test("tells about a mention while the inbox is open", async ({ page, api, browser }) => {
  const project = await api.createProject();
  const issue = await api.createIssue(project, `Ask about ${project.key}`);
  const me = await api.get<{ id: string }>("/me");
  await page.goto(`/w/${slug}/inbox`);
  const other = await signedIn(browser, member.email);
  await new Api(other.request).post(`/issues/${issue.id}/comments`, {
    body: `Could you look, [@${admin.name}](/u/${me.id})?`,
  });
  const entry = page.getByRole("listitem").filter({ hasText: `Ask about ${project.key}` });
  await expect(entry.getByText("mentioned you")).toBeVisible();
  await entry.getByText(`Ask about ${project.key}`).click();
  await expect(page.getByText("Could you look,")).toBeVisible();
  await other.context().close();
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

test("changes how long an issue takes by the ends of its bar", async ({ page, api }) => {
  const project = await api.createProject();
  // Wednesday and Thursday of a week in the middle of this month.
  const middle = new Date();
  middle.setUTCDate(15);
  const day = (weekday: number) => {
    const date = new Date(middle);
    date.setUTCDate(middle.getUTCDate() - ((middle.getUTCDay() + 6) % 7) + weekday);
    return date.toISOString().slice(0, 10);
  };
  const { id } = await api.createIssue(project, "Repair the roaster", {
    start_date: day(2),
    due_date: day(3),
  });
  await page.goto(view(project, "calendar"));
  const bar = page.getByRole("button", { name: /Repair the roaster/ });
  const dates = () => api.get(`/issues/${id}`);
  /** Takes the bar a few pixels from its left or right edge and drops it on a day. */
  const pull = async (end: "left" | "right", target: string) => {
    const from = await bar.boundingBox();
    const to = await page.locator(`[data-date="${target}"]`).boundingBox();
    if (!from || !to) throw new Error("The calendar is not visible");
    const x = end === "left" ? from.x + 3 : from.x + from.width - 3;
    const y = from.y + from.height / 2;
    await page.mouse.move(x, y);
    await page.mouse.down();
    await page.mouse.move(x + 10, y, { steps: 3 });
    await page.mouse.move(to.x + to.width / 2, to.y + to.height / 2, { steps: 10 });
    await page.mouse.up();
  };
  await pull("right", day(5));
  await expect.poll(dates).toMatchObject({ start_date: day(2), due_date: day(5) });
  await pull("left", day(1));
  await expect.poll(dates).toMatchObject({ start_date: day(1), due_date: day(5) });
  await pull("left", day(4));
  await expect.poll(dates).toMatchObject({ start_date: day(4), due_date: day(5) });
  // An end does not pass the other one.
  await pull("right", day(3));
  await expect.poll(dates).toMatchObject({ start_date: day(4), due_date: day(4) });
  await expect(page).toHaveURL(view(project, "calendar"));
});

test("plans an issue without a date by dropping it on a day", async ({ page, api }) => {
  const project = await api.createProject();
  const { id } = await api.createIssue(project, "Order new cups");
  const day = `${new Date().toISOString().slice(0, 8)}15`;
  await page.goto(view(project, "calendar"));
  await expect(page.getByText("No issue has a date yet")).toBeVisible();
  const row = await page
    .getByRole("list", { name: "No date" })
    .getByRole("button", { name: /Order new cups/ })
    .boundingBox();
  const to = await page.locator(`[data-date="${day}"]`).boundingBox();
  if (!row || !to) throw new Error("The calendar is not visible");
  await page.mouse.move(row.x + 40, row.y + row.height / 2);
  await page.mouse.down();
  await page.mouse.move(row.x + 60, row.y + row.height / 2, { steps: 3 });
  await page.mouse.move(to.x + to.width / 2, to.y + to.height / 2, { steps: 10 });
  await page.mouse.up();
  await expect
    .poll(() => api.get(`/issues/${id}`))
    .toMatchObject({ start_date: day, due_date: day });
  await expect(page.getByRole("button", { name: /Order new cups/ })).toBeVisible();
  // A click on the free part of a day opens the form with that day.
  await page.locator(`[data-day-button="${day}"]`).click({ position: { x: 60, y: 60 } });
  await expect(page.getByRole("dialog", { name: "New issue" })).toBeVisible();
});

test("gives everybody a row in a week that several have work in", async ({ page, api }) => {
  const project = await api.createProject();
  const me = await api.get<{ id: string }>("/me");
  const today = new Date().toISOString().slice(0, 10);
  await api.createIssue(project, "Repair the roaster", { due_date: today, assignee_id: me.id });
  await page.goto(view(project, "calendar"));
  await page.getByRole("radio", { name: "Week", exact: true }).click();
  await expect(page.getByRole("button", { name: /Repair the roaster/ })).toBeVisible();
  const row = (name: string) => page.getByRole("heading", { level: 3, name });
  await expect(row(admin.name)).toHaveCount(0);
  // What nobody has yet is no second person.
  await api.createIssue(project, "Order new cups", { due_date: today });
  await expect(page.getByRole("button", { name: /Order new cups/ })).toBeVisible();
  await expect(row(admin.name)).toHaveCount(0);
  const { user: helper } = await api.post<{ user: { id: string } }>(
    `/workspaces/${await api.workspaceId()}/agents`,
    { name: `Helper ${project.key}` },
  );
  await api.createIssue(project, "Clean the grinder", { due_date: today, assignee_id: helper.id });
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
  const today = new Date().toISOString().slice(0, 10);
  await api.createIssue(project, "Still roasting", { due_date: today });
  await api.createIssue(project, "Already roasted", { due_date: today, status_id: done?.id });
  await page.goto(view(project, "timeline"));
  const bar = (title: string) => page.getByRole("button", { name: `${title}, ` });
  await expect(bar("Still roasting")).toBeVisible();
  await expect(bar("Already roasted")).toHaveCount(0);
  // The month in view keeps its name, although its first day is out of sight.
  const month = new Date().toLocaleDateString("en", { month: "long", year: "numeric" });
  await expect(page.getByText(month, { exact: true }).first()).toBeInViewport();
  await page.getByRole("button", { name: "Display" }).click();
  await page.getByRole("menuitemcheckbox", { name: "Show completed" }).click();
  await page.keyboard.press("Escape");
  await expect(bar("Already roasted")).toBeVisible();
  await page.reload();
  await expect(bar("Already roasted")).toBeVisible();
});

test("sets dates on the timeline by a click and changes them by the end of the bar", async ({
  page,
  api,
}) => {
  const project = await api.createProject();
  const { id, key } = await api.createIssue(project, "Repair the roaster");
  await page.goto(view(project, "timeline"));
  await expect(page.getByText("No issue has a date yet")).toBeVisible();
  const days = page.getByRole("button", { name: `Dates of ${key}` }).last();
  const lane = await days.locator("xpath=ancestor::li").boundingBox();
  if (!lane) throw new Error("The row is not visible");
  await page.mouse.click(900, lane.y + lane.height / 2);
  const bar = page.getByRole("button", { name: /Repair the roaster, / });
  await expect(bar).toBeVisible();
  const issue = () => api.get<{ start_date: string; due_date: string }>(`/issues/${id}`);
  const length = async () => {
    const { start_date, due_date } = await issue();
    return (Date.parse(due_date) - Date.parse(start_date)) / 86_400_000 + 1;
  };
  await expect.poll(length).toBe(7);
  const box = await bar.boundingBox();
  if (!box) throw new Error("The bar is not visible");
  const y = box.y + box.height / 2;
  await page.mouse.move(box.x + box.width - 3, y);
  await page.mouse.down();
  // One day is a seventh of the bar.
  await page.mouse.move(box.x + box.width - 3 + (box.width / 7) * 3, y, { steps: 6 });
  await page.mouse.up();
  await expect.poll(length).toBe(10);
  // The click that ends the drag opens nothing.
  await expect(page).toHaveURL(view(project, "timeline"));
  // A title is always in view, so the days stay in place when it gets the focus.
  const place = await bar.boundingBox();
  await page.getByRole("link", { name: "Repair the roaster" }).focus();
  await expect(bar).toBeInViewport();
  expect(await bar.boundingBox()).toEqual(place);
});
