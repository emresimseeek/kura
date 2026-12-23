import type { Page } from "@playwright/test";
import { slug } from "./env";
import { type Api, expect, type Project, test } from "./test";

const view = (project: Project, name: string) => `/w/${slug}/p/${project.key}/${name}`;
const day = (now: Date, later = 0) =>
  new Date(now.getTime() + later * 864e5).toISOString().slice(0, 10);

/** Issues below an epic: a finished one, a planned one and a late one. */
async function plan(page: Page, api: Api) {
  const project = await api.createProject();
  const { statuses, types } = await api.get<{
    statuses: { id: string; category: string }[];
    types: { id: string; level: string }[];
  }>(`/projects/${project.id}`);
  const status_id = statuses.find(({ category }) => category === "done")?.id;
  const type_id = types.find(({ level }) => level === "epic")?.id;
  const epic = await api.createIssue(project, "Winter beans", { type_id });
  const parent_id = epic.id;
  const done = await api.createIssue(project, "Choose the sacks", { parent_id, status_id });
  // The server says when it was finished, and the page takes that moment for the present.
  const { resolved_at } = await api.get<{ resolved_at: number }>(`/issues/${done.id}`);
  const now = new Date(resolved_at);
  await page.clock.setFixedTime(now);
  const add = (title: string, later: number) =>
    api.createIssue(project, title, {
      parent_id,
      start_date: day(now, later),
      due_date: day(now, later),
    });
  const planned = await add("Print the labels", 1);
  const late = await add("Order the beans", -1);
  const due = async ({ id }: { id: string }) =>
    (await api.get<{ due_date: string }>(`/issues/${id}`)).due_date;
  return { project, epic, status_id, now, planned, late, due };
}

test("counts what is finished and planned, and gives what is late a row", async ({ page, api }) => {
  const { project, now, planned, due } = await plan(page, api);
  await page.goto(view(project, "timeline"));
  const list = page.getByRole("list", { name: "Timeline" });
  const row = (title: string) => list.getByRole("link", { name: title });
  await expect(
    list.getByRole("button", { name: /^1 finished, Today, Winter beans$/ }),
  ).toBeVisible();
  await expect(row("Order the beans")).toBeVisible();
  await expect(row("Choose the sacks")).toHaveCount(0);
  await expect(row("Print the labels")).toHaveCount(0);
  await page.getByRole("button", { name: "1 late" }).click();
  await expect(row("Order the beans")).toBeFocused();

  // The list of a number opens and moves its issues with the keys alone.
  const number = list.getByRole("button", { name: /^1 planned, .*, Winter beans$/ });
  await number.focus();
  await page.keyboard.press("Enter");
  const issue = page.getByRole("dialog").getByRole("link", { name: /Print the labels/ });
  await expect(issue).toBeFocused();
  await page.keyboard.press("Shift+ArrowRight");
  await expect.poll(() => due(planned)).toBe(day(now, 2));
  await expect(issue).toBeFocused();
  await page.keyboard.press("Escape");
  await expect(issue).toHaveCount(0);

  await page.getByRole("button", { name: "Display" }).click();
  await page.getByRole("menuitemcheckbox", { name: "Every issue in a row" }).click();
  await page.keyboard.press("Escape");
  await expect(row("Print the labels")).toBeVisible();
  await page.reload();
  await expect(row("Print the labels")).toBeVisible();
});

test("drags a late issue over the wide present to another day", async ({ page, api }) => {
  const { project, now, late, due } = await plan(page, api);
  await page.goto(view(project, "timeline"));
  const list = page.getByRole("list", { name: "Timeline" });
  const bar = list.getByRole("button", { name: `${late.key} Order the beans, ` });
  const planned = list.getByRole("button", { name: /^1 planned, .*, Winter beans$/ });
  await expect(planned).toBeVisible();
  await bar.hover();
  await page.mouse.down();
  await planned.hover({ force: true });
  await page.mouse.up();
  await expect.poll(() => due(late)).toBe(day(now, 1));
  // It stays under the hand, although it is no longer late.
  await expect(bar).toBeVisible();
  await expect(page.getByRole("button", { name: "1 late" })).toHaveCount(0);
});

test("shows finished epics only when asked", async ({ page, api }) => {
  const { project, epic, status_id, planned, late } = await plan(page, api);
  for (const { id } of [planned, late, epic]) await api.patch(`/issues/${id}`, { status_id });
  await page.goto(view(project, "timeline"));
  const row = page.getByRole("link", { name: "Winter beans" });
  await expect(page.getByText("Nothing on the timeline")).toBeVisible();
  await expect(row).toHaveCount(0);
  await page.getByRole("button", { name: "Show finished epics" }).click();
  await expect(row).toBeVisible();
  await expect(
    page.getByRole("button", { name: /^\d finished, .*, Winter beans$/ }).first(),
  ).toBeVisible();
});
