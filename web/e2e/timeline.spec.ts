import { slug } from "./env";
import { expect, type Project, test } from "./test";

const view = (project: Project, name: string) => `/w/${slug}/p/${project.key}/${name}`;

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
