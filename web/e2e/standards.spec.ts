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
  await page.getByRole("button", { name: "New issue", exact: true }).click();
  const dialog = page.getByRole("dialog", { name: "New issue" });
  await expect(dialog.getByRole("heading", { name: "What to do" })).toBeVisible();
  await dialog.getByLabel("Title").fill("Only an idea");
  await dialog.getByRole("button", { name: "Create issue" }).click();
  await expect(dialog.getByRole("alert")).toHaveText("Still missing:");
  await dialog.getByRole("button", { name: "Create in Backlog" }).click();
  await expect(dialog).toHaveCount(0);
  const issue = await api.get<{ description: string; checklist_total: number }>(
    `/issues/${project.key}-1`,
  );
  expect(issue).toMatchObject({ description: "", checklist_total: 0 });
});

test("asks for dates on new issues and leaves older ones alone", async ({ page, api }) => {
  const project = await api.createProject();
  const old = await api.createIssue(project, "From before");
  await page.goto(`/settings/w/${slug}/p/${project.key}/standards`);
  const dates = page.getByRole("switch", { name: /^New issues need a start and a due date/ });
  const savedDates = page.waitForResponse(
    (response) =>
      response.request().method() === "PUT" &&
      new URL(response.url()).pathname === `/api/v1/projects/${project.id}/standards/dates`,
  );
  await dates.click();
  await expect(dates).toBeChecked();
  expect((await savedDates).ok()).toBe(true);

  await page.goto(`/w/${slug}/p/${project.key}/board`);
  await expect(page.getByRole("heading", { level: 1, name: "Board" })).toBeVisible();
  await page.getByRole("button", { name: "New issue", exact: true }).click();
  const dialog = page.getByRole("dialog", { name: "New issue" });
  // The browser may have kept the project from before, so the form learns of it a moment later.
  await expect(dialog.getByText("Still missing:")).toBeVisible();
  await dialog.getByLabel("Title").fill("With dates");
  await dialog.getByRole("button", { name: "Create issue" }).click();
  await expect(dialog.getByRole("alert")).toHaveText("Still missing:");
  await expect(dialog.getByRole("button", { name: /^Start date/ })).toBeFocused();
  await dialog.getByRole("radio", { name: "1 week" }).click();
  await dialog.getByRole("button", { name: "Create issue" }).click();
  await expect(dialog).toHaveCount(0);
  expect(await api.get<{ standard_missing: unknown[] }>(`/issues/${old.key}`)).toMatchObject({
    standard_missing: [],
  });

  // Whoever begins an older one is asked when it is due, and may go on without an answer.
  await page.goto(`/w/${slug}/issue/${old.key}`);
  await page.getByRole("button", { name: "Status: Todo" }).click();
  await page.getByRole("option", { name: "In Progress" }).click();
  const asked = page.getByRole("dialog", { name: `When is ${old.key} due?` });
  await asked.getByRole("button", { name: "Not now" }).click();
  await expect(asked).toHaveCount(0);
  await expect(page.getByRole("button", { name: "Status: In Progress" })).toBeVisible();
  await expect(page.getByRole("button", { name: /^Start date: \w+ \d+/ })).toBeVisible();
  await expect(page.getByRole("button", { name: "Due date: Set due date" })).toBeVisible();
});

test("asks for dates in every project of a workspace, and one project stays out", async ({
  page,
  api,
}) => {
  // Its own workspace, because the switch holds for every project in it.
  const name = `Dates ${Date.now()}`;
  const workspace = await api.post<{ id: string; slug: string }>("/workspaces", { name });
  const make = (key: string) =>
    api.post<{ id: string }>(`/workspaces/${workspace.id}/projects`, { name: key, key });
  const [, left] = [await make("STAYS"), await make("LEFT")];
  const missing = async (id: string) =>
    (await api.get<{ required_fields: object }>(`/projects/${id}`)).required_fields;
  const dates = page.getByRole("switch", { name: /^New issues need a start and a due date/ });
  const question = page.getByRole("alertdialog");

  await page.goto(`/settings/w/${workspace.slug}/standards`);
  await dates.click();
  await expect(question).toContainText("STAYS and LEFT");
  await question.getByRole("button", { name: "Ask for dates" }).click();
  await expect(question).toHaveCount(0);
  await expect(dates).toBeChecked();

  await page.goto(`/settings/w/${workspace.slug}/p/LEFT/standards`);
  await expect(page.getByText("Set for the whole workspace.")).toBeVisible();
  const savedLeft = page.waitForResponse(
    (response) =>
      response.request().method() === "PUT" &&
      new URL(response.url()).pathname === `/api/v1/projects/${left.id}/standards/dates`,
  );
  await dates.click();
  await expect(page.getByText("This project is left out.")).toBeVisible();
  await expect(dates).not.toBeChecked();
  expect((await savedLeft).ok()).toBe(true);
  expect(await missing(left.id)).toEqual({});
  expect(await missing((await make("LATER")).id)).not.toEqual({});
});

test("asks for the dates of a sub-issue with the form", async ({ page, api }) => {
  const project = await api.createProject();
  const { types } = await api.get<{ types: { id: string; level: string }[] }>(
    `/projects/${project.id}`,
  );
  const epic = await api.createIssue(project, "The whole", {
    type_id: types.find((type) => type.level === "epic")?.id,
    start_date: "2027-03-01",
    due_date: "2027-03-12",
  });
  await api.send("PUT", `/projects/${project.id}/standards/dates`, { required: true });
  await page.goto(`/w/${slug}/issue/${epic.key}`);
  await page.getByRole("button", { name: "Add sub-issue" }).click();
  await page.getByLabel("Title of the sub-issue").fill("A part");
  await page.keyboard.press("Enter");
  const dialog = page.getByRole("dialog", { name: "New issue" });
  await dialog.getByRole("button", { name: /^Dates of / }).click();
  await dialog.getByRole("button", { name: "Create issue" }).click();
  await expect(dialog).toHaveCount(0);
  expect(await api.get(`/issues/${project.key}-2`)).toMatchObject({
    title: "A part",
    parent_id: epic.id,
    start_date: "2027-03-01",
    due_date: "2027-03-12",
  });
});

test("asks how the work was checked before an issue is done, or for a reason", async ({
  page,
  api,
}) => {
  const project = await api.createProject({ standards: "on" });
  const { types } = await api.get<{ types: { id: string; name: string }[] }>(
    `/projects/${project.id}`,
  );
  const task = types.find((type) => type.name === "Task")?.id;
  await api.send("PUT", `/projects/${project.id}/standards/${task}`, {
    body: "## Reason\n",
    sections: [],
    fields: [],
  });
  const written = await api.createIssue(project, "Oil the hinges", { type_id: task });
  const open = await api.createIssue(project, "Paint the fence", {
    type_id: task,
    description: "- [x] Sand it\n- [ ] Paint it\n",
  });

  await page.goto(`/settings/w/${slug}/p/${project.key}/standards`);
  await page.getByRole("button", { name: "Edit Task" }).click();
  const form = page.getByRole("dialog", { name: "Standard for Task" });
  await expect(form.getByRole("checkbox", { name: /merged/ })).toHaveCount(0);
  await form.getByRole("checkbox", { name: "A section says how it was checked" }).click();
  await form.getByRole("checkbox", { name: "All boxes are ticked" }).click();
  await form.getByRole("button", { name: "Save standard" }).click();
  await expect(form).toHaveCount(0);
  await expect(page.getByText("2 rules before done")).toBeVisible();

  const finish = async (key: string) => {
    await page.goto(`/w/${slug}/issue/${key}`);
    await page.getByRole("button", { name: /^Status:/ }).click();
    await page.getByRole("option", { name: "Done", exact: true }).click();
    return page.getByRole("dialog", { name: `Finish ${key}` });
  };
  const first = await finish(written.key);
  await first.getByRole("button", { name: "Finish" }).click();
  await expect(first.getByRole("alert")).toHaveText("Say how it was checked, or give a reason.");
  await first.getByRole("textbox", { name: "How it was checked" }).click();
  await page.keyboard.type("Opened every door twice.");
  await first.getByRole("button", { name: "Finish" }).click();
  await expect(first).toHaveCount(0);
  await expect(page.getByRole("button", { name: "Status: Done" })).toBeVisible();
  await expect(page.getByRole("heading", { name: "How it was checked" })).toBeVisible();

  const second = await finish(open.key);
  await expect(second).toContainText("1 box is still open.");
  await second.getByLabel("Finish anyway, because").fill("The rain does the rest");
  await second.getByRole("button", { name: "Finish" }).click();
  await expect(second).toHaveCount(0);
  await expect(page.getByRole("button", { name: "Status: Done" })).toBeVisible();
  await page.getByRole("tab", { name: "History" }).click();
  await expect(
    page.getByText(/although something was missing: The rain does the rest/),
  ).toBeVisible();
});
