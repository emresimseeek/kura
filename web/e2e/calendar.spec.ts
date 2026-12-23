import { admin, slug } from "./env";
import { expect, type Project, test } from "./test";

const view = (project: Project, name: string) => `/w/${slug}/p/${project.key}/${name}`;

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
