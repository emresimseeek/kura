import type { Page } from "@playwright/test";
import { admin, password, slug } from "./env";
import { type Api, expect, type Project, signedOut, test } from "./test";

type Issue = {
  title: string;
  status_id: string;
  priority: string;
  label_ids: string[];
  description: string;
  estimate: number | null;
  start_date: string | null;
  due_date: string | null;
};
type Status = { id: string; name: string };

const view = (project: Project, name: string) => `/w/${slug}/p/${project.key}/${name}`;
const read = (api: Api, key: string) => api.get<Issue>(`/issues/${key}`);

async function statusNames(api: Api, project: Project) {
  const { statuses } = await api.get<{ statuses: Status[] }>(`/projects/${project.id}`);
  return (id: string) => statuses.find((status) => status.id === id)?.name;
}
const card = (page: Page, title: string) => page.getByRole("link", { name: title });
const column = (page: Page, name: string) => page.getByRole("list", { name });

async function newIssue(page: Page) {
  await page.getByRole("button", { name: "New issue", exact: true }).click();
  return page.getByRole("dialog", { name: "New issue" });
}

test("writes an issue", async ({ page, api }) => {
  const project = await api.createProject();
  await page.goto(view(project, "board"));
  const dialog = await newIssue(page);
  await dialog.getByRole("button", { name: "Create issue" }).click();
  await expect(dialog.getByLabel("Title")).toBeFocused();
  // Standards are off here, so nothing is offered.
  await expect(dialog.getByRole("heading", { name: "What to do" })).toHaveCount(0);
  await dialog.getByLabel("Title").fill("Fix the grinder");
  await dialog.getByRole("button", { name: /^Priority/ }).click();
  await page.getByRole("option", { name: "High" }).click();
  await dialog.getByLabel("Title").press("ControlOrMeta+Enter");
  await expect(dialog).toHaveCount(0);
  await expect(card(page, "Fix the grinder")).toBeVisible();
  expect(await read(api, `${project.key}-1`)).toMatchObject({
    title: "Fix the grinder",
    description: "",
    priority: "high",
  });
});

test("names a similar issue while a title is typed, and finishes a duplicate", async ({
  page,
  api,
}) => {
  const project = await api.createProject();
  const first = await api.createIssue(project, "Grinder makes a loud noise");
  await page.goto(view(project, "board"));
  const dialog = await newIssue(page);
  const title = dialog.getByLabel("Title");
  await title.fill("Loud noise from the grinder");
  const similar = dialog.getByRole("region", { name: "Similar open issues" });
  await expect(similar.getByRole("link", { name: first.key })).toBeVisible();
  // Esc is for the list first. It does not come back.
  await title.press("Escape");
  await expect(similar).toHaveCount(0);
  await expect(dialog.getByRole("button", { name: "1 similar" })).toHaveCount(0);
  await dialog.getByRole("button", { name: "Create issue" }).click();
  await expect(dialog).toHaveCount(0);

  const key = `${project.key}-2`;
  await page.goto(`/w/${slug}/issue/${key}`);
  await page.getByRole("button", { name: "Actions", exact: true }).click();
  await page.getByRole("menuitem", { name: "Duplicate of…" }).click();
  // The similar one is on top and chosen already.
  await expect(page.getByRole("option").first()).toContainText(first.key);
  await page.keyboard.press("Enter");
  await expect(page.getByText(`${key} is done as a duplicate of ${first.key}`)).toBeVisible();
  const name = await statusNames(api, project);
  expect(name((await read(api, key)).status_id)).toBe("Done");
  expect(name((await read(api, first.key)).status_id)).toBe("Todo");
});

test("an address opens the filled form after the sign-in, and only its button creates", async ({
  api,
  browser,
}) => {
  const project = await api.createProject();
  const { types } = await api.get<{ types: { id: string; level: string }[] }>(
    `/projects/${project.id}`,
  );
  const parent = await api.createIssue(project, "Open a shop", { priority: "high" });
  const type_id = types.find((type) => type.level === "subtask")?.id;
  await api.createIssue(project, "Find a place", { type_id, parent_id: parent.id });
  await api.post(`/issues/${parent.id}/template`, { name: "New shop" });

  const context = await browser.newContext({ storageState: signedOut });
  const page = await context.newPage();
  const search = new URLSearchParams({
    project: project.key,
    template: "new shop",
    title: "Open in Tarnwick",
    labels: "nothing",
  });
  await page.goto(`/new?${search}`);
  await page.getByLabel("Email").fill(admin.email);
  await page.getByLabel("Password").fill(password);
  await page.getByLabel("Password").press("Enter");
  const dialog = page.getByRole("dialog", { name: "New issue" });
  await expect(dialog.getByLabel("Title")).toHaveValue("Open in Tarnwick");
  await expect(dialog.getByText("Left out: label nothing")).toBeVisible();
  await expect(dialog.getByRole("button", { name: "Also creates 1 sub-issue" })).toBeVisible();
  await expect(page).toHaveURL(view(project, "list"));

  await dialog.getByRole("button", { name: "Create issue" }).click();
  await expect(page.getByText(`${project.key}-3 created with 1 sub-issue`)).toBeVisible();
  expect(await read(api, `${project.key}-3`)).toMatchObject({ priority: "high" });
  expect(await read(api, `${project.key}-4`)).toMatchObject({ title: "Find a place" });
  // Loading again opens nothing.
  await page.reload();
  await expect(card(page, "Open in Tarnwick")).toBeVisible();
  await expect(dialog).toHaveCount(0);
  await context.close();
});

test("keeps the rare fields of a new issue behind a button", async ({ page, api }) => {
  const project = await api.createProject();
  await page.goto(view(project, "board"));
  const dialog = await newIssue(page);
  await dialog.getByLabel("Title").fill("Order filters");
  await expect(dialog.getByRole("button", { name: /^Assignee/ })).toBeVisible();
  await expect(dialog.getByLabel("Estimate")).toHaveCount(0);
  await dialog.getByRole("button", { name: "More fields" }).click();
  await dialog.getByLabel("Estimate").fill("3");
  // A field with a value stays.
  await dialog.getByRole("button", { name: "Fewer fields" }).click();
  await expect(dialog.getByRole("button", { name: /^Repeat/ })).toHaveCount(0);
  await expect(dialog.getByLabel("Estimate")).toHaveValue("3");
  // Also while it is emptied to type another value.
  await dialog.getByLabel("Estimate").fill("");
  await dialog.getByLabel("Estimate").fill("5");
  await dialog.getByRole("button", { name: "Create issue" }).click();
  await expect(dialog).toHaveCount(0);
  await expect(card(page, "Order filters")).toBeVisible();
  expect(await read(api, `${project.key}-1`)).toMatchObject({ estimate: 5 });
});

test("a duration fills the dates of a new issue, and of one that is there", async ({
  page,
  api,
}) => {
  const project = await api.createProject();
  await page.goto(view(project, "board"));
  const dialog = await newIssue(page);
  await dialog.getByLabel("Title").fill("Clean the machine");
  await dialog.getByRole("radio", { name: "3 days" }).click();
  await expect(dialog.getByLabel("Duration in days")).toHaveValue("3");
  await dialog.getByRole("button", { name: "Create issue" }).click();
  await expect(dialog).toHaveCount(0);
  const key = `${project.key}-1`;
  const { start_date: start, due_date: due } = await read(api, key);
  expect(Date.parse(String(due)) - Date.parse(String(start))).toBe(2 * 86_400_000);

  await page.goto(`/w/${slug}/issue/${key}`);
  await page.getByRole("button", { name: "Duration: 3 days" }).click();
  await page.getByRole("radio", { name: "1 week" }).click();
  await expect(page.getByRole("button", { name: "Duration: 1 week" })).toBeVisible();
  await expect.poll(async () => (await read(api, key)).start_date).toBe(start);
});

test("moves a card with the keyboard", async ({ page, api }) => {
  const project = await api.createProject();
  const nameOf = await statusNames(api, project);
  const { key } = await api.createIssue(project, "Taste the new roast");
  await page.goto(view(project, "board"));
  const status = async () => nameOf((await read(api, key)).status_id);
  await expect(column(page, "Todo").getByRole("link", { name: "Taste the new" })).toBeVisible();

  await card(page, "Taste the new roast").focus();
  await page.keyboard.press("Space");
  await expect(page.getByText(`Picked up ${key}`)).toBeAttached();
  await page.keyboard.press("ArrowRight");
  await expect(page.getByText(`${key} is over In Progress`)).toBeAttached();
  await page.keyboard.press("Space");
  await expect.poll(status).toBe("In Progress");
});

test("every column of a board scrolls by itself", async ({ page, api }) => {
  const project = await api.createProject();
  const { statuses } = await api.get<{ statuses: Status[] }>(`/projects/${project.id}`);
  const idOf = (name: string) => statuses.find((status) => status.name === name)?.id;
  for (let number = 1; number <= 24; number++) {
    await api.createIssue(project, `Order cups ${number}`, { status_id: idOf("Todo") });
  }
  await api.createIssue(project, "Taste the new roast", { status_id: idOf("Done") });
  await page.goto(view(project, "board"));

  const heading = page.getByRole("heading", { level: 2, name: "Todo" });
  const [last, other] = [card(page, "Order cups 24"), card(page, "Taste the new roast")];
  await expect(other).toBeInViewport();
  await expect(last).not.toBeInViewport();
  await card(page, "Order cups 2").first().hover();
  await page.mouse.wheel(0, 5000);
  await expect(last).toBeInViewport();
  await expect(heading).toBeInViewport();
  await expect(other).toBeInViewport();
});

test("changes several issues at once from the list", async ({ page, api }) => {
  const project = await api.createProject();
  for (const title of ["First", "Second", "Third"]) await api.createIssue(project, title);
  await page.goto(view(project, "list"));
  await page.getByLabel(`Select ${project.key}-1`).click();
  await page.getByLabel(`Select ${project.key}-3`).click({ modifiers: ["Shift"] });
  const bar = page.getByLabel("Change the selected issues");
  await expect(bar).toContainText("3 selected");
  await bar.getByRole("button", { name: "Priority" }).click();
  await page.getByRole("option", { name: "Urgent" }).click();
  const priorities = () =>
    Promise.all([1, 2, 3].map(async (n) => (await read(api, `${project.key}-${n}`)).priority));
  await expect.poll(priorities).toEqual(["urgent", "urgent", "urgent"]);
});

test("takes a change of several issues back, except where somebody else went on", async ({
  page,
  api,
}) => {
  const project = await api.createProject();
  for (const title of ["First", "Second", "Third"]) await api.createIssue(project, title);
  await page.goto(view(project, "list"));
  await page.getByLabel(`Select ${project.key}-1`).click();
  await page.getByLabel(`Select ${project.key}-3`).click({ modifiers: ["Shift"] });
  const bar = page.getByLabel("Change the selected issues");
  await bar.getByRole("button", { name: "Priority" }).click();
  await page.getByRole("option", { name: "Urgent" }).click();
  await expect(page.getByText("3 issues changed", { exact: true })).toBeVisible();
  const second = await api.get<{ id: string }>(`/issues/${project.key}-2`);
  await api.patch(`/issues/${second.id}`, { priority: "low" });

  await bar.getByRole("button", { name: "Clear selection" }).click();
  await page.keyboard.press("Control+z");
  await expect(page.getByText("2 of 3 changed back")).toBeVisible();
  await expect(page.getByText(`${project.key}-2: changed by you since`)).toBeVisible();
  const priorities = await Promise.all(
    [1, 2, 3].map(async (n) => (await read(api, `${project.key}-${n}`)).priority),
  );
  expect(priorities).toEqual(["none", "low", "none"]);
});

test("filters a list and saves the filter", async ({ page, api }) => {
  const project = await api.createProject();
  await api.createIssue(project, "Loud alarm", { priority: "urgent" });
  await api.createIssue(project, "Quiet corner");
  await page.goto(view(project, "list"));
  await expect(card(page, "Quiet corner")).toBeVisible();
  await page.getByRole("button", { name: "Filter", exact: true }).click();
  await page.getByRole("option", { name: "Priority" }).click();
  await page.getByRole("option", { name: "Urgent" }).click();
  await page.keyboard.press("Escape");
  await expect(card(page, "Quiet corner")).toHaveCount(0);
  await expect(card(page, "Loud alarm")).toBeVisible();

  const name = `Urgent in ${project.key}`;
  await page.getByRole("button", { name: "Saved filters" }).click();
  await page.getByText("Save filter").click();
  await page.getByRole("dialog").getByLabel("Name").fill(name);
  await page.getByRole("dialog").getByRole("button", { name: /Save/ }).click();
  await expect(page.getByRole("dialog")).toHaveCount(0);
  await page.getByRole("button", { name: "Clear filters" }).click();
  await expect(card(page, "Quiet corner")).toBeVisible();
  await page.getByRole("button", { name: "Saved filters" }).click();
  await page.getByText(name).click();
  await expect(card(page, "Quiet corner")).toHaveCount(0);
});

test("pins a filter over all projects, with its count", async ({ page, api }) => {
  const [one, two] = [await api.createProject(), await api.createProject()];
  await api.createIssue(one, "Loud alarm", { priority: "urgent" });
  await api.createIssue(two, "Loud bell", { priority: "urgent" });
  await api.createIssue(two, "Quiet corner");
  await page.goto(
    `/w/${slug}/issues?filters=${encodeURIComponent(`project_id=${one.id},${two.id}`)}`,
  );
  await expect(card(page, "Quiet corner")).toBeVisible();
  await page.getByRole("button", { name: "Filter", exact: true }).click();
  await page.getByRole("option", { name: "Priority" }).click();
  await page.getByRole("option", { name: "Urgent" }).click();
  await page.keyboard.press("Escape");
  await expect(card(page, "Quiet corner")).toHaveCount(0);

  const name = `Loud in ${one.key} and ${two.key}`;
  await page.getByRole("button", { name: "Saved filters" }).click();
  await page.getByText("Save filter").click();
  await page.getByRole("dialog").getByLabel("Name").fill(name);
  await page.getByRole("dialog").getByRole("button", { name: /Save/ }).click();
  await expect(page.getByRole("dialog")).toHaveCount(0);
  // The button names the filter that is in use.
  await page.getByRole("button", { name }).click();
  await page.getByRole("menuitem", { name: "Pin to the sidebar" }).click();

  const pin = page.getByRole("region", { name: "Pinned" }).getByRole("link", { name });
  await expect(pin).toHaveAccessibleName(`${name} 2 issues`);
  await page.getByRole("link", { name: "All issues" }).click();
  await api.createIssue(one, "Loud horn", { priority: "urgent" });
  await expect(pin).toHaveAccessibleName(`${name} 3 issues`);
  await pin.click();
  await expect(card(page, "Loud horn")).toBeVisible();
  await expect(card(page, "Quiet corner")).toHaveCount(0);
});

test("works on an issue: text, label, comment, file and history", async ({ page, api }) => {
  const project = await api.createProject();
  const { key } = await api.createIssue(project, "Old title", { description: "Before." });
  await page.goto(`/w/${slug}/issue/${key}`);
  const main = page.getByRole("main");
  await main.getByRole("textbox", { name: "Add a description…" }).click();
  await page.keyboard.press("End");
  await page.keyboard.type(" And after.");
  const save = main.getByRole("button", { name: /^Save/ });
  await save.click();
  // It goes when the answer is here.
  await expect(save).toHaveCount(0);
  expect((await read(api, key)).description).toBe("Before. And after.");

  await main.getByRole("textbox", { name: "Title" }).fill("New title");
  await page.keyboard.press("Enter");
  await expect.poll(async () => (await read(api, key)).title).toBe("New title");

  await main.getByRole("button", { name: /^Labels:/ }).click();
  await page.getByRole("option", { name: "Security" }).click();
  await page.keyboard.press("Escape");
  await expect.poll(async () => (await read(api, key)).label_ids).toHaveLength(1);

  const chooser = page.waitForEvent("filechooser");
  await main.getByRole("button", { name: "Add file" }).click();
  await (await chooser).setFiles({
    name: "notes.txt",
    mimeType: "text/plain",
    buffer: Buffer.from("made up"),
  });
  await expect(main.getByRole("link", { name: "notes.txt", exact: true })).toBeVisible();

  await main.getByRole("textbox", { name: "Write a comment" }).click();
  await page.keyboard.type("Looks **right** to me");
  await main.getByRole("button", { name: "Add comment" }).click();
  await expect(main.getByRole("article").getByText("Looks right to me")).toBeVisible();

  await main.getByRole("tab", { name: "History" }).click();
  await expect(main.getByRole("tabpanel")).toContainText("changed the title");
});

test("opens an issue in the panel and closes it", async ({ page, api }) => {
  const project = await api.createProject();
  const { key } = await api.createIssue(project, "Look closer");
  await page.goto(view(project, "board"));
  await card(page, "Look closer").click();
  const panel = page.getByRole("complementary", { name: new RegExp(key) });
  await expect(panel.getByRole("textbox", { name: "Title" })).toHaveValue("Look closer");
  await panel.getByRole("button", { name: "Close" }).click();
  await expect(panel).toHaveCount(0);
  await expect(page.locator("[data-panel-exit]")).toHaveCount(0);
  await expect(page).toHaveURL(view(project, "board"));
});

test("removes the panel after closing with Escape", async ({ page, api }) => {
  const project = await api.createProject();
  const { key } = await api.createIssue(project, "Close by key");
  await page.goto(view(project, "board"));
  await card(page, "Close by key").click();
  const panel = page.getByRole("complementary", { name: new RegExp(key) });
  await expect(panel.getByRole("textbox", { name: "Title" })).toHaveValue("Close by key");
  await page.keyboard.press("Escape");
  await expect(panel).toHaveCount(0);
  await expect(page.locator("[data-panel-exit]")).toHaveCount(0);
  await expect(page).toHaveURL(view(project, "board"));
});

test("adds a custom field and fills it in", async ({ page, api }) => {
  const project = await api.createProject();
  const { key } = await api.createIssue(project, "Has a field");
  await page.goto(`/settings/w/${slug}/p/${project.key}/fields`);
  await page.getByRole("button", { name: "Add field" }).first().click();
  const dialog = page.getByRole("dialog");
  await dialog.getByLabel("Name").fill("Machine");
  await dialog.getByRole("button", { name: /Save field/ }).click();
  await expect(dialog).toHaveCount(0);
  await page.goto(`/w/${slug}/issue/${key}`);
  await page.getByRole("button", { name: /empty fields/ }).click();
  const field = page.getByRole("textbox", { name: "Machine" });
  await field.fill("Lever");
  await field.press("Enter");
  const fields = async () =>
    Object.values((await api.get<{ fields: object }>(`/issues/${key}`)).fields);
  await expect.poll(fields).toEqual(["Lever"]);
});

test("says what is wrong with a number", async ({ page, api }) => {
  const project = await api.createProject();
  const { key } = await api.createIssue(project, "Count the cups");
  await page.goto(`/w/${slug}/issue/${key}`);
  await page.getByRole("button", { name: /empty fields/ }).click();
  const estimate = page.getByRole("textbox", { name: "Estimate" });
  await estimate.fill("many");
  await estimate.press("Enter");
  await expect(page.getByText("Enter a number.")).toBeVisible();
  await estimate.fill("2,5");
  await estimate.press("Enter");
  await expect(page.getByText("Enter a number.")).toHaveCount(0);
  await expect.poll(async () => (await read(api, key)).estimate).toBe(2.5);
});

test("takes the # away from a key that was typed in full", async ({ page, api }) => {
  const project = await api.createProject();
  const { key } = await api.createIssue(project, "Named elsewhere");
  await page.goto(view(project, "board"));
  const dialog = await newIssue(page);
  await dialog.getByLabel("Title").fill("Names it");
  await dialog.getByRole("textbox", { name: "Description" }).click();
  await page.keyboard.type(`See #${key} first`);
  await dialog.getByRole("button", { name: "Create issue" }).click();
  await expect(dialog).toHaveCount(0);
  expect((await read(api, `${project.key}-2`)).description).toBe(`See ${key} first`);
});

test("keeps a plain space behind a key that was typed in full", async ({ page, api }) => {
  const project = await api.createProject();
  const { key } = await api.createIssue(project, "Named elsewhere");
  await page.goto(view(project, "board"));
  const dialog = await newIssue(page);
  await dialog.getByLabel("Title").fill("Names it");
  await dialog.getByRole("textbox", { name: "Description" }).click();
  await page.keyboard.type(`See ${key}`);
  await expect(dialog.locator(".issue-chip")).toBeVisible();
  await page.keyboard.type(" first");
  await dialog.getByRole("button", { name: "Create issue" }).click();
  await expect(dialog).toHaveCount(0);
  expect((await read(api, `${project.key}-2`)).description).toBe(`See ${key} first`);
});
