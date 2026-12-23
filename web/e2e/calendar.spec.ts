import { admin, slug } from "./env";
import { type Api, expect, type Project, test } from "./test";

const view = (project: Project, name: string) => `/w/${slug}/p/${project.key}/${name}`;

/** Finishes an issue, and says when that was. */
async function finish(api: Api, project: Project, id: string): Promise<number> {
  const { statuses } = await api.get<{ statuses: { id: string; category: string }[] }>(
    `/projects/${project.id}`,
  );
  const status_id = statuses.find(({ category }) => category === "done")?.id;
  await api.patch(`/issues/${id}`, { status_id });
  return (await api.get<{ resolved_at: number }>(`/issues/${id}`)).resolved_at;
}

test("opens today with what is to do, and finished work is a number", async ({ page, api }) => {
  const project = await api.createProject();
  const me = await api.get<{ id: string }>("/me");
  const { id } = await api.createIssue(project, "Order new cups");
  // The day of finishing comes from the server, so the clock of the page follows it.
  const now = await finish(api, project, id);
  await page.clock.setFixedTime(now);
  const today = new Date(now).toISOString().slice(0, 10);
  const mine = { due_date: today, assignee_id: me.id };
  await api.createIssue(project, "Repair the roaster", mine);

  await page.goto(view(project, "calendar"));
  const day = page.getByRole("button", { name: /Today, 1 planned, 1 finished$/ });
  await expect(day).toHaveAttribute("aria-expanded", "true");
  const work = page.getByRole("button", { name: `Repair the roaster ${admin.name}` });
  await expect(work).toBeVisible();
  const cups = page.getByRole("button", { name: /Order new cups/ });
  await expect(cups).toHaveCount(0);
  await page.getByRole("button", { name: "1 finished", exact: true }).click();
  await expect(cups).toBeVisible();
  await day.click();
  await expect(work).toHaveCount(0);

  // In the month what is open stands on its days, and what is finished is in the list of a number.
  await page.getByRole("radio", { name: "Month", exact: true }).click();
  await expect(page.getByRole("button", { name: /Repair the roaster/ })).toBeVisible();
  await expect(cups).toHaveCount(0);
  await page.getByRole("button", { name: /: 1 finished$/ }).click();
  await expect(cups).toBeVisible();

  // The icon of the filter says that one is in use.
  await page.goto(`${view(project, "calendar")}?filters=priority%3Dhigh`);
  await expect(page.getByRole("button", { name: "Filter, 1 in use" })).toBeVisible();
  await expect(page.getByText("No issue matches the filters")).toBeVisible();
});

test("moves an issue to other days with the keys and the mouse", async ({ page, api }) => {
  const project = await api.createProject();
  await page.clock.setFixedTime("2026-01-14T12:00:00Z");
  const dates = { start_date: "2026-01-14", due_date: "2026-01-15" };
  await api.createIssue(project, "Clean the grinder", dates);
  await page.goto(view(project, "calendar"));
  const day = (name: string) => page.getByRole("button", { name: new RegExp(`^${name}`) });
  const issue = page.getByRole("button", { name: /Clean the grinder/ });

  // Tab reaches one line, and from there the arrows go on.
  await day("Wednesday, January 14").focus();
  await page.keyboard.press("ArrowDown");
  await expect(day("Thursday, January 15, 1 planned")).toBeFocused();
  await page.keyboard.press("ArrowRight");
  await expect(issue).toBeVisible();
  await page.keyboard.press("ArrowRight");
  await expect(issue).toBeFocused();

  // The day it goes to opens and keeps the focus on it, also in another week.
  await page.keyboard.press("Shift+ArrowRight");
  await expect(day("Friday, January 16, 1 planned")).toHaveAttribute("aria-expanded", "true");
  await expect(issue).toBeFocused();
  await expect(issue).toContainText("Jan 15 – Jan 16");
  await page.keyboard.press("Shift+ArrowDown");
  await expect(day("Friday, January 23, 1 planned")).toHaveAttribute("aria-expanded", "true");
  await expect(issue).toBeFocused();

  await issue.hover();
  await page.mouse.down();
  // The first move takes the issue, the second one is over the day.
  await day("Tuesday, January 20").hover();
  await day("Monday, January 19").hover();
  await expect(page.locator("[data-date='2026-01-19'][data-target]")).toBeVisible();
  await page.mouse.up();
  await expect(day("Monday, January 19, 1 planned")).toBeVisible();
  await day("Monday, January 19").click();
  await expect(issue).toContainText("Jan 18 – Jan 19");
});
