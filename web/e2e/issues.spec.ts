import type { Page } from "@playwright/test";
import { member, slug } from "./env";
import { type Api, expect, type Project, signedIn, test } from "./test";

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

test("writes an issue with the keyboard", async ({ page, api }) => {
  const project = await api.createProject();
  await page.goto(view(project, "board"));
  await expect(page.getByRole("heading", { level: 1, name: "Board" })).toBeVisible();
  await page.keyboard.press("c");
  const dialog = page.getByRole("dialog", { name: "New issue" });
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

test("keeps the rare fields of a new issue behind a button", async ({ page, api }) => {
  const project = await api.createProject();
  await page.goto(view(project, "board"));
  await expect(page.getByRole("heading", { level: 1, name: "Board" })).toBeVisible();
  await page.keyboard.press("c");
  const dialog = page.getByRole("dialog", { name: "New issue" });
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
  await expect(page.getByRole("heading", { level: 1, name: "Board" })).toBeVisible();
  await page.keyboard.press("c");
  const dialog = page.getByRole("dialog", { name: "New issue" });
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

test("moves cards with mouse and keyboard, and a second person sees it", async ({
  page,
  api,
  browser,
}) => {
  const project = await api.createProject();
  const nameOf = await statusNames(api, project);
  const { key } = await api.createIssue(project, "Taste the new roast");
  const other = await signedIn(browser, member.email);
  await Promise.all([page.goto(view(project, "board")), other.goto(view(project, "board"))]);
  const status = async () => nameOf((await read(api, key)).status_id);
  await expect(column(page, "Todo").getByRole("link", { name: "Taste the new" })).toBeVisible();
  await expect(card(other, "Taste the new roast")).toBeVisible();

  await card(page, "Taste the new roast").focus();
  // All at once: a key pressed before the card is measured must not get lost.
  await Promise.all(["Space", "ArrowRight"].map((name) => page.keyboard.press(name)));
  await expect(page.getByText(`${key} is over In Progress`)).toBeAttached();
  await page.keyboard.press("Space");
  await expect.poll(status).toBe("In Progress");
  await expect(
    column(other, "In Progress").getByRole("link", { name: "Taste the new" }),
  ).toBeVisible();

  const from = await card(page, "Taste the new roast").boundingBox();
  const to = await column(page, "In Review").boundingBox();
  if (!from || !to) throw new Error("The board is not visible");
  await page.mouse.move(from.x + 40, from.y + 15);
  await page.mouse.down();
  await page.mouse.move(from.x + 70, from.y + 25, { steps: 5 });
  await page.mouse.move(to.x + to.width / 2, to.y + 120, { steps: 15 });
  await page.mouse.up();
  await expect.poll(status).toBe("In Review");
  await expect(
    column(other, "In Review").getByRole("link", { name: "Taste the new" }),
  ).toBeVisible();
  await other.context().close();
});

test("every column of a board scrolls by itself and keeps its place", async ({ page, api }) => {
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
  const [before, beside] = [await heading.boundingBox(), await other.boundingBox()];
  await expect(last).not.toBeInViewport();
  await card(page, "Order cups 2").first().hover();
  await page.mouse.wheel(0, 5000);
  await expect(last).toBeInViewport();
  expect(await heading.boundingBox()).toEqual(before);
  expect(await other.boundingBox()).toEqual(beside);

  await page.getByRole("link", { name: "List", exact: true }).click();
  await expect(page.getByRole("heading", { level: 1, name: "List" })).toBeVisible();
  await page.goBack();
  await expect(last).toBeInViewport();
});

test("dragging to the end of a column scrolls it", async ({ page, api }) => {
  const project = await api.createProject();
  const nameOf = await statusNames(api, project);
  const { statuses } = await api.get<{ statuses: Status[] }>(`/projects/${project.id}`);
  const review = statuses.find((status) => status.name === "In Review")?.id;
  for (let number = 1; number <= 24; number++) {
    await api.createIssue(project, `Order cups ${number}`, { status_id: review });
  }
  const { key } = await api.createIssue(project, "Taste the new roast");
  await page.goto(view(project, "board"));

  const from = await card(page, "Taste the new roast").boundingBox();
  const to = await page.getByRole("heading", { level: 2, name: "In Review" }).boundingBox();
  const height = page.viewportSize()?.height;
  if (!from || !to || !height) throw new Error("The board is not visible");
  await page.mouse.move(from.x + 40, from.y + 15);
  await page.mouse.down();
  await page.mouse.move(to.x + 40, height / 2, { steps: 15 });
  await page.mouse.move(to.x + 40, height - 60, { steps: 5 });
  await expect(card(page, "Order cups 24")).toBeInViewport();
  await page.mouse.up();
  await expect.poll(async () => nameOf((await read(api, key)).status_id)).toBe("In Review");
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

test("works on an issue: text, label, comment, file and history", async ({ page, api }) => {
  const project = await api.createProject();
  const { key } = await api.createIssue(project, "Old title", { description: "Before." });
  await page.goto(`/w/${slug}/issue/${key}`);
  const main = page.getByRole("main");
  await main.getByRole("textbox", { name: "Title" }).fill("New title");
  await page.keyboard.press("Enter");
  await expect.poll(async () => (await read(api, key)).title).toBe("New title");

  await main.getByText("Before.").click();
  await page.keyboard.press("End");
  await page.keyboard.type(" And after.");
  await main.getByRole("button", { name: /^Save/ }).click();
  await expect.poll(async () => (await read(api, key)).description).toBe("Before. And after.");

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

test("opens an issue in the panel and closes it with Escape", async ({ page, api }) => {
  const project = await api.createProject();
  const { key } = await api.createIssue(project, "Look closer");
  await page.goto(view(project, "board"));
  await card(page, "Look closer").click();
  const panel = page.getByRole("complementary", { name: new RegExp(key) });
  await expect(panel.getByRole("textbox", { name: "Title" })).toHaveValue("Look closer");
  await page.keyboard.press("Escape");
  await expect(panel).toHaveCount(0);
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
  await expect(card(page, "Named elsewhere")).toBeVisible();
  await page.keyboard.press("c");
  const dialog = page.getByRole("dialog", { name: "New issue" });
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
  await expect(card(page, "Named elsewhere")).toBeVisible();
  await page.keyboard.press("c");
  const dialog = page.getByRole("dialog", { name: "New issue" });
  await dialog.getByLabel("Title").fill("Names it");
  await dialog.getByRole("textbox", { name: "Description" }).click();
  await page.keyboard.type(`See ${key} first`);
  await dialog.getByRole("button", { name: "Create issue" }).click();
  await expect(dialog).toHaveCount(0);
  expect((await read(api, `${project.key}-2`)).description).toBe(`See ${key} first`);
});

test("opens an issue in a page from before an update", async ({ page, api }) => {
  const project = await api.createProject();
  await api.createIssue(project, "Clean the mill");
  await page.goto(view(project, "board"));
  await expect(card(page, "Clean the mill")).toBeVisible();
  // The new version has other scripts. What this page still wants to load is gone.
  await page.route("**/assets/*.js", (route) => route.fulfill({ status: 404 }));
  page.once("request", function reloaded(request) {
    if (request.isNavigationRequest()) void page.unroute("**/assets/*.js");
    else page.once("request", reloaded);
  });
  await card(page, "Clean the mill").click();
  await expect(page.getByRole("complementary").getByText("Clean the mill").first()).toBeVisible();
});
