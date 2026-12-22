import { slug } from "./env";
import { expect, test } from "./test";

test("asks for what a standard misses before an issue leaves the backlog", async ({
  page,
  api,
}) => {
  const project = await api.createProject();
  const { statuses, types } = await api.get<{
    statuses: { id: string; category: string }[];
    types: { id: string; name: string }[];
  }>(`/projects/${project.id}`);
  const task = types.find((type) => type.name === "Task")?.id;
  await api.send("PUT", `/projects/${project.id}/standards/${task}`, {
    body: "## Reason\n\nWhy now?\n",
    sections: [{ heading: "Reason", required: true }],
    fields: [],
  });
  const { key } = await api.createIssue(project, "Move the counter", {
    type_id: task,
    status_id: statuses.find((status) => status.category === "backlog")?.id,
  });

  await page.goto(`/settings/w/${slug}/p/${project.key}/standards`);
  await page.getByRole("combobox", { name: "Check standards in this project" }).click();
  await page.getByRole("option", { name: "On", exact: true }).click();
  const confirm = page.getByRole("alertdialog");
  await expect(confirm).toContainText("1 issue is incomplete");
  await confirm.getByRole("button", { name: "Turn on standards" }).click();
  await expect(confirm).toHaveCount(0);

  await page.goto(`/w/${slug}/issue/${key}`);
  const main = page.getByRole("main");
  await expect(main.getByText("Still missing:")).toBeVisible();
  await main.getByRole("button", { name: /^Status:/ }).click();
  await page.getByRole("option", { name: "Todo" }).click();
  const dialog = page.getByRole("dialog", { name: `Complete ${key}` });
  await expect(dialog).toContainText("The status changes to Todo once this is filled in.");
  await dialog.getByRole("button", { name: "Save and continue" }).click();
  await expect(dialog.getByRole("alert")).toHaveText("Write something in this section.");
  await dialog.getByRole("textbox", { name: "Reason" }).click();
  await page.keyboard.type("The queue blocks the door.");
  await dialog.getByRole("button", { name: "Save and continue" }).click();
  await expect(dialog).toHaveCount(0);
  await expect(main.getByRole("button", { name: "Status: Todo" })).toBeVisible();
  await expect(main.getByText("The queue blocks the door.")).toBeVisible();
  await expect(main.getByText("Still missing:")).toHaveCount(0);
});

test("offers the text of the standard and does not save it untouched", async ({ page, api }) => {
  const project = await api.createProject({ standards: "on" });
  await page.goto(`/w/${slug}/p/${project.key}/board`);
  await expect(page.getByRole("heading", { level: 1, name: "Board" })).toBeVisible();
  await page.keyboard.press("c");
  const dialog = page.getByRole("dialog", { name: "New issue" });
  await expect(dialog.getByRole("heading", { name: "What to do" })).toBeVisible();
  await dialog.getByLabel("Title").fill("Only an idea");
  await dialog.getByRole("button", { name: "Create issue" }).click();
  await expect(dialog).toHaveCount(0);
  const issue = await api.get<{ description: string; checklist_total: number }>(
    `/issues/${project.key}-1`,
  );
  expect(issue).toMatchObject({ description: "", checklist_total: 0 });
});
