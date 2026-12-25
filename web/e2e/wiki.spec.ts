import type { Page } from "@playwright/test";
import { member, slug } from "./env";
import { type Api, expect, type Project, signedIn, test } from "./test";

type WikiPage = {
  id: string;
  title: string;
  body: string;
  state: string;
  parent_id: string | null;
};

const createPage = (api: Api, project: Project, title: string, fields: object = {}) =>
  api.post<WikiPage>(`/spaces/${project.space_id}/pages`, { title, ...fields });

const addressOf = (project: Project, page?: WikiPage) =>
  `/w/${slug}/p/${project.key}/wiki${page ? `/${page.id}` : ""}`;

const textOf = (page: Page) => page.getByRole("textbox", { name: "Page text" });
const tree = (page: Page) => page.getByRole("navigation", { name: "Pages" });
const saved = (page: Page) => expect(page.getByText("Saved", { exact: true })).toBeVisible();

async function save(page: Page) {
  await page.keyboard.press("Control+s");
  await saved(page);
}

test("writes a page with every kind of block and finds it again", async ({ page, api }) => {
  const project = await api.createProject();
  const issue = await api.createIssue(project, "Grind size chart");
  const wikiPage = await createPage(api, project, "Notes");
  await page.goto(addressOf(project, wikiPage));
  await textOf(page).click();

  await page.keyboard.type("## Plan\nSome **bold** text\n[ ] First task\nSecond task\n\n");
  await page.keyboard.type(`Ask @${member.name.split(" ")[0]}`);
  await page.getByRole("option", { name: member.name }).click();
  await page.keyboard.type(`about ${issue.key} today\n`);
  await page.keyboard.type("/table");
  await page.getByRole("option", { name: "Table" }).click();
  await page.keyboard.type("Ürün");
  await page.keyboard.press("Tab");
  await page.keyboard.type("Adet");
  await textOf(page).getByRole("checkbox").first().click();
  await save(page);

  const { body } = await api.get<WikiPage>(`/pages/${wikiPage.id}`);
  expect(body).toContain("## Plan\n\nSome **bold** text");
  expect(body).toContain("[x] First task");
  expect(body).toContain(`[@${member.name}](/u/`);
  expect(body).toContain("| Ürün | Adet |");

  await page.reload();
  await expect(textOf(page).getByRole("heading", { name: "Plan" })).toBeVisible();
  await expect(textOf(page).getByRole("checkbox").first()).toBeChecked();
  await expect(page.getByRole("button", { name: `${issue.key} Grind size chart` })).toBeVisible();
});

test("saves a tick by itself, without a word about the rest", async ({ page, api }) => {
  const project = await api.createProject();
  const wikiPage = await createPage(api, project, "Opening", {
    body: "* [ ] Lights\n* [ ] Door\n",
  });
  await page.goto(addressOf(project, wikiPage));
  await textOf(page).getByRole("checkbox").nth(1).click();
  await saved(page);
  const { body } = await api.get<WikiPage>(`/pages/${wikiPage.id}`);
  expect(body).toBe("* [ ] Lights\n* [x] Door\n");
  await page.reload();
  await expect(textOf(page).getByRole("checkbox").nth(1)).toBeChecked();
});

test("opens a page at the heading in the address, also in a folded part", async ({ page, api }) => {
  const project = await api.createProject();
  const long = "Text\n\n".repeat(60);
  const wikiPage = await createPage(api, project, "Handbook", {
    body: `## Çözüm\n\n${long}<details>\n<summary>More</summary>\n\n## Çözüm\n\n</details>\n\n${long}`,
  });
  // Wide enough for the outline beside the text.
  await page.setViewportSize({ width: 1600, height: 800 });
  await page.goto(`/p/${wikiPage.id}#çözüm-1`);
  const headings = textOf(page).getByRole("heading", { name: "Çözüm" });
  await expect(headings.nth(1)).toBeInViewport();
  await page.getByRole("link", { name: "Çözüm" }).first().click();
  await expect(headings.first()).toBeInViewport();
  await expect(headings.nth(1)).not.toBeInViewport();
});

test("draws a diagram under the content security policy", async ({ page, api }) => {
  const project = await api.createProject();
  const body = "```mermaid\ngraph TD\nA[Bean] --> B[Cup]\n```\n";
  await page.goto(addressOf(project, await createPage(api, project, "Diagram", { body })));
  const drawing = page.getByRole("img", { name: "Diagram" });
  await expect(drawing).toBeVisible();
  await expect
    .poll(() => drawing.evaluate((image: HTMLImageElement) => image.naturalWidth))
    .toBeGreaterThan(0);
});

test("keeps a list of issues in a page as it is now", async ({ page, api, browser }) => {
  const project = await api.createProject();
  const issue = await api.createIssue(project, "Descale the machine");
  const wikiPage = await createPage(api, project, "Launch");
  await page.goto(addressOf(project, wikiPage));
  await textOf(page).click();
  await page.keyboard.type("/iss");
  await page.getByRole("option", { name: "Issues" }).click();
  const row = (at: Page, title: string) => textOf(at).getByRole("link", { name: title });
  await expect(row(page, "Descale the machine")).toBeVisible();
  await page.keyboard.type("Behind the list");
  await save(page);
  const { body } = await api.get<WikiPage>(`/pages/${wikiPage.id}`);
  expect(body).toBe(
    `\`\`\`issues\nproject_id: ${project.id}\ncategory: !done\nlimit: 10\n\`\`\`\n\nBehind the list`,
  );

  // Others change issues, and the page shows it without being changed itself.
  await api.createIssue(project, "Order filters");
  await expect(row(page, "Order filters")).toBeVisible();
  await api.patch(`/issues/${issue.id}`, { title: "Descale both machines" });
  await expect(row(page, "Descale both machines")).toBeVisible();
  const { statuses } = await api.get<{ statuses: { id: string; category: string }[] }>(
    `/projects/${project.id}`,
  );
  const done = statuses.find((status) => status.category === "done")?.id;
  await api.patch(`/issues/${issue.id}`, { status_id: done });
  await expect(row(page, "Descale both machines")).toBeHidden();
  await expect(row(page, "Order filters")).toBeVisible();

  // Everyone sees only what they may see: the project of this list is not open to the other one.
  const workspace = await api.workspaceId();
  const spaces = await api.get<{ id: string; project_id: string | null }[]>(
    `/workspaces/${workspace}/spaces`,
  );
  const space = spaces.find(({ project_id }) => !project_id)?.id;
  const shared = await api.post<WikiPage>(`/spaces/${space}/pages`, { title: "Open work", body });
  await api.patch(`/projects/${project.id}`, { visibility: "private" });
  const other = await signedIn(browser, member.email);
  await other.goto(`/w/${slug}/wiki/${shared.id}`);
  await expect(other.getByText("This list shows something you cannot open.")).toBeVisible();
  await expect(other.getByText("Order filters")).toBeHidden();
  await other.context().close();
});

test("opens the table menu next to its button", async ({ page, api }) => {
  const project = await api.createProject();
  const body = "| Name | Count |\n| --- | --- |\n| Tea | 3 |\n";
  const wikiPage = await createPage(api, project, "Table", { body });
  await page.goto(addressOf(project, wikiPage));
  await textOf(page).getByRole("cell", { name: "Tea" }).click();
  const button = page.getByRole("button", { name: "Column", exact: true });
  await button.click();
  const distance = async () => {
    const [menu, anchor] = [await page.getByRole("menu").boundingBox(), await button.boundingBox()];
    return Math.abs((menu?.x ?? 0) - (anchor?.x ?? 0));
  };
  await expect.poll(distance).toBeLessThan(20);
  await page.getByRole("menuitem", { name: "Add column to the right" }).click();
  await save(page);
  expect((await api.get<WikiPage>(`/pages/${wikiPage.id}`)).body).toContain("| Name |  | Count |");
});

test("changes the size of a picture", async ({ page, api }) => {
  const project = await api.createProject();
  const wikiPage = await createPage(api, project, "Picture", { body: "Look:" });
  await page.goto(addressOf(project, wikiPage));
  await textOf(page).click();
  await page.keyboard.press("End");
  await page.keyboard.type("\n/image");
  const chooser = page.waitForEvent("filechooser");
  await page.getByRole("option", { name: "Image or file" }).click();
  const picture = await page.evaluate(() => {
    const canvas = document.createElement("canvas");
    canvas.width = 300;
    return canvas.toDataURL().split(",")[1] ?? "";
  });
  await (await chooser).setFiles({
    name: "beans.png",
    mimeType: "image/png",
    buffer: Buffer.from(picture, "base64"),
  });
  const image = page.getByRole("img", { name: "beans.png" });
  await expect
    .poll(() => image.evaluate((element: HTMLImageElement) => element.naturalWidth))
    .toBe(300);
  await image.click();
  await page.getByRole("button", { name: "Smaller" }).click();
  await save(page);
  expect((await api.get<WikiPage>(`/pages/${wikiPage.id}`)).body).toMatch(
    /!\[beans\.png\]\(\/api\/v1\/files\/\S+#width=2\d\d\)/,
  );
});

test("makes an issue out of selected text", async ({ page, api }) => {
  const project = await api.createProject();
  const body = "Order new filters.\n\nThe rest stays.";
  const wikiPage = await createPage(api, project, "Meeting", { body });
  await page.goto(addressOf(project, wikiPage));
  await textOf(page).getByText("Order new filters.").click({ clickCount: 3 });
  await page.getByRole("button", { name: "Create issue" }).click();
  const dialog = page.getByRole("dialog", { name: "New issue" });
  await expect(dialog.getByRole("textbox", { name: "Title" })).toHaveValue("Order new filters.");
  await dialog.getByRole("button", { name: "Create issue" }).click();
  await expect(textOf(page).getByText(`${project.key}-1`)).toBeVisible();
  await save(page);
  expect((await api.get<WikiPage>(`/pages/${wikiPage.id}`)).body).toBe(
    `${project.key}-1\n\nThe rest stays.`,
  );
});

test("nests, moves, trashes and restores pages", async ({ page, api }) => {
  const project = await api.createProject();
  const guide = await createPage(api, project, "Guide");
  const brewing = await createPage(api, project, "Brewing");
  await createPage(api, project, "A long title that does not fit into the narrow list of pages");
  const parentOf = async (id: string) => (await api.get<WikiPage>(`/pages/${id}`)).parent_id;
  await page.goto(addressOf(project));
  const row = (name: string) => tree(page).getByRole("link", { name });

  await tree(page).getByRole("button", { name: "Actions for Brewing" }).click();
  await page.getByRole("menuitem", { name: "Move to", exact: true }).click();
  const dialog = page.getByRole("dialog", { name: "Move page" });
  await dialog.getByLabel("Parent page").click();
  await page.getByRole("option", { name: "Guide", exact: true }).click();
  await dialog.getByRole("button", { name: "Move page" }).click();
  await expect.poll(() => parentOf(brewing.id)).toBe(guide.id);

  // The menu of a page is inside the list, however long the title is.
  const past = () =>
    tree(page)
      .getByRole("button", { name: "Actions for A long title" })
      .evaluate((menu) => {
        const list = menu.closest("nav")?.getBoundingClientRect().right ?? 0;
        return menu.getBoundingClientRect().right - list;
      });
  await expect.poll(past).toBeLessThan(0);

  await tree(page).getByRole("button", { name: "Actions for Guide" }).click();
  await page.getByRole("menuitem", { name: "Move to trash" }).click();
  await page.getByRole("alertdialog").getByRole("button", { name: "Move to trash" }).click();
  await expect(page.getByRole("alertdialog")).toHaveCount(0);
  await expect(row("Guide")).toHaveCount(0);
  await page.goto(addressOf(project, guide));
  await expect(page.getByText("This page is in the trash.")).toBeVisible();
  await expect(page.getByRole("button", { name: "Add label" })).toHaveCount(0);
  await page.getByRole("button", { name: "Restore page" }).click();
  await expect(row("Guide")).toBeVisible();
});

test("takes a ZIP through the preview into the tree", async ({ page, api }) => {
  const from = await api.createProject();
  const guide = await createPage(api, from, "Guide");
  const setup = await createPage(api, from, "Setup", { parent_id: guide.id, body: "Boil water." });
  await createPage(api, from, "Notes", { body: `See [the setup](/p/${setup.id}).` });
  const zip = await page.request.get(`/api/v1/spaces/${from.space_id}/export`);

  const project = await api.createProject();
  await page.goto(addressOf(project));
  await tree(page).getByRole("button", { name: "Import Markdown" }).click();
  const dialog = page.getByRole("dialog", { name: "Import Markdown" });
  await dialog
    .getByLabel("Markdown or ZIP file")
    .setInputFiles({ name: "docs.zip", mimeType: "application/zip", buffer: await zip.body() });
  await dialog.getByRole("button", { name: "Preview" }).click();
  await expect(dialog.getByRole("status")).toHaveText("3 pages");
  await expect(dialog.getByRole("navigation").getByText("Setup")).toBeVisible();
  expect(await api.get(`/spaces/${project.space_id}/pages`)).toEqual([]);

  await dialog.getByRole("button", { name: "Import 3 pages" }).click();
  await expect(page.getByText("3 pages imported")).toBeVisible();
  await expect(page.getByRole("textbox", { name: "Title", exact: true })).toHaveValue("Guide");
  await tree(page).getByRole("link", { name: "Notes" }).click();
  const made = await api.get<WikiPage[]>(`/spaces/${project.space_id}/pages`);
  const copy = made.find((item) => item.title === "Setup");
  const link = textOf(page).getByRole("link", { name: "the setup" });
  await expect(link).toHaveAttribute("href", `/p/${copy?.id}`);
});

test("gives the list of pages as much room as was dragged", async ({ page, api }) => {
  const project = await api.createProject();
  const wikiPage = await createPage(api, project, "Full comparison of flat and conical burrs");
  await page.setViewportSize({ width: 1440, height: 800 });
  await page.goto(addressOf(project, wikiPage));
  const edge = page.getByRole("separator", { name: "Width of the list of pages" });
  const usual = "288";
  await expect(edge).toHaveAttribute("aria-valuenow", usual);
  const width = () => tree(page).evaluate((list) => list.getBoundingClientRect().width);
  const before = await width();

  const box = await edge.boundingBox();
  if (!box) throw new Error("The edge is not on the screen");
  const x = box.x + box.width / 2;
  await page.mouse.move(x, 400);
  await page.mouse.down();
  await page.mouse.move(x + 120, 420, { steps: 4 });
  await page.mouse.up();
  await expect(edge).toHaveAttribute("aria-valuenow", "408");
  expect(await width()).toBe(before + 120);

  await page.reload();
  await expect(edge).toHaveAttribute("aria-valuenow", "408");
  // The page keeps its room in a smaller window, and the choice stays.
  await edge.press("End");
  await expect(edge).toHaveAttribute("aria-valuenow", "640");
  await page.setViewportSize({ width: 1024, height: 800 });
  await expect(edge).toHaveAttribute("aria-valuenow", "354");
  await page.setViewportSize({ width: 1440, height: 800 });
  await expect(edge).toHaveAttribute("aria-valuenow", "640");

  await edge.dblclick();
  await expect(edge).toHaveAttribute("aria-valuenow", usual);
  await page.reload();
  await expect(edge).toHaveAttribute("aria-valuenow", usual);
});

test("goes on with the page read last, as long as it is there", async ({ page, api, browser }) => {
  const project = await api.createProject();
  await createPage(api, project, "First");
  const second = await createPage(api, project, "Second");
  const welcome = page.getByText("No page is open");
  const title = page.getByRole("textbox", { name: "Title" });

  await page.goto(addressOf(project));
  await expect(welcome).toBeVisible();
  await tree(page).getByRole("link", { name: "Second" }).click();
  await expect(title).toHaveValue("Second");
  await page.goto(`/w/${slug}/p/${project.key}/board`);
  await page
    .getByRole("navigation", { name: "Main navigation" })
    .getByRole("link", { name: "Wiki", exact: true })
    .click();
  await expect(title).toHaveValue("Second");
  await expect(page).toHaveURL(new RegExp(`${second.id}$`));

  // Somebody else in another browser starts at the beginning.
  const other = await signedIn(browser, member.email);
  await other.goto(addressOf(project));
  await expect(other.getByText("No page is open")).toBeVisible();
  await other.context().close();

  // On a phone the list of pages is the start.
  await page.setViewportSize({ width: 375, height: 800 });
  await page.goto(addressOf(project));
  await expect(tree(page).getByRole("link", { name: "First" })).toBeVisible();
  await expect(title).toHaveCount(0);
  await page.setViewportSize({ width: 1280, height: 800 });

  await api.send("DELETE", `/pages/${second.id}`);
  await page.goto(addressOf(project));
  await expect(welcome).toBeVisible();
});

test("lists what can be added in one line, and a section only once it has something", async ({
  page,
  api,
}) => {
  const project = await api.createProject();
  // Other tests have an issue of nearly this name, and the search looks in all projects.
  const title = `Order cups ${project.key}`;
  const issue = await api.createIssue(project, title);
  const wikiPage = await createPage(api, project, "Supplies");
  await page.goto(addressOf(project, wikiPage));
  await expect(page.getByRole("heading", { name: "Comments" })).toBeVisible();
  await expect(page.getByRole("heading", { name: "Linked issues" })).toHaveCount(0);
  await expect(page.getByRole("heading", { name: "Files" })).toHaveCount(0);

  await page.getByRole("button", { name: "Link issue" }).click();
  await page.getByPlaceholder("Search issues").fill(title);
  await page.getByRole("option", { name: title }).click();
  await expect(page.getByPlaceholder("Search issues")).toHaveCount(0);
  await expect(page.getByRole("region", { name: "Linked issues" })).toContainText(issue.key);
  await page.getByRole("button", { name: `Unlink ${issue.key}` }).click();
  await expect(page.getByRole("heading", { name: "Linked issues" })).toHaveCount(0);

  await page.locator("input[type=file][aria-label='Add file']").setInputFiles({
    name: "cups.txt",
    mimeType: "text/plain",
    buffer: Buffer.from("Twenty"),
  });
  await expect(page.getByRole("region", { name: "Files" })).toContainText("cups.txt");

  await page.getByRole("button", { name: "Actions for Supplies" }).last().click();
  await page.getByRole("menuitem", { name: "Make draft" }).click();
  await expect(page.getByRole("button", { name: "Publish", exact: true })).toBeVisible();
});

test("lists what was deleted together once in the trash", async ({ page, api }) => {
  const project = await api.createProject();
  const manual = await createPage(api, project, `Manual ${project.key}`);
  const chapter = await createPage(api, project, `Chapter ${project.key}`, {
    parent_id: manual.id,
  });
  const section = await createPage(api, project, `Section ${project.key}`, {
    parent_id: chapter.id,
  });
  await api.send("DELETE", `/pages/${manual.id}`);
  await page.goto(`/w/${slug}/trash`);
  const entry = page.getByRole("main").getByRole("listitem").filter({ hasText: project.key });
  await expect(entry).toHaveCount(1);
  await expect(entry).toContainText(`Manual ${project.key}`);
  await expect(entry).toContainText("with 2 pages below");

  await entry.getByRole("button", { name: "Actions for Manual" }).click();
  await page.getByRole("menuitem", { name: "Delete for good" }).click();
  await expect(page.getByText("2 items below go with it.")).toBeVisible();
  await page.getByRole("button", { name: "Cancel" }).click();

  await entry.getByRole("button", { name: "Restore" }).click();
  await expect(entry).toHaveCount(0);
  const back = await api.get<WikiPage & { deleted_at: number | null }>(`/pages/${section.id}`);
  expect([back.parent_id, back.deleted_at]).toEqual([chapter.id, null]);
});

test("keeps the text of two people who write at once", async ({ page, api, browser }) => {
  const project = await api.createProject();
  const wikiPage = await createPage(api, project, "Shared", { body: "First.\n\nSecond." });
  const other = await signedIn(browser, member.email);
  await page.goto(addressOf(project, wikiPage));
  await other.goto(addressOf(project, wikiPage));

  await textOf(other).getByText("Second.").click();
  await other.keyboard.press("End");
  await other.keyboard.type(" Theirs.");
  await textOf(page).getByText("First.").click();
  await page.keyboard.press("End");
  await page.keyboard.type(" Mine.");
  await save(page);

  // The other one learns of it at the latest when the server refuses the older text.
  await other.keyboard.press("Control+s");
  await expect(other.getByText("Someone else changed this while you were writing")).toBeVisible();
  await expect(textOf(other)).toContainText("Second. Theirs.");
  await other.getByRole("button", { name: "Keep mine" }).click();
  const body = async () => (await api.get<WikiPage>(`/pages/${wikiPage.id}`)).body;
  await expect.poll(body).toContain("Second. Theirs.");
  await page.reload();
  await expect(textOf(page)).toContainText("Second. Theirs.");

  // Nothing is lost: the version that was replaced is in the history.
  await page.getByRole("button", { name: "History", exact: true }).click();
  const history = page.getByRole("dialog", { name: "Page history" });
  await history.getByRole("button", { name: "Version 2" }).click();
  await history.getByRole("button", { name: "Restore this version" }).click();
  await page.getByRole("alertdialog").getByRole("button", { name: "Restore this version" }).click();
  await expect(textOf(page)).toContainText("First. Mine.");
  await other.context().close();
});

test("publishes a draft once its required sections are filled in", async ({ page, api }) => {
  const project = await api.createProject({ standards: "on" });
  await page.goto(addressOf(project));
  await page.getByRole("button", { name: "New page" }).click();
  const dialog = page.getByRole("dialog", { name: "New page" });
  await dialog.getByLabel("Title").fill("Pick a roaster");
  await dialog.getByLabel("Template").click();
  await page.getByRole("option", { name: "Decision" }).click();
  await dialog.getByRole("button", { name: "Create page" }).click();
  await page.waitForURL(/\/wiki\/.+/);
  const id = page.url().split("/").at(-1);

  await page.getByRole("button", { name: "Publish", exact: true }).click();
  const missing = page.getByRole("dialog", { name: "Complete this page" });
  for (const name of ["Context", "Decision", "Consequences"]) {
    await missing.getByRole("textbox", { name }).fill(`Our ${name.toLowerCase()}.`);
  }
  await missing.getByRole("button", { name: "Save and continue" }).click();
  // The page behind the dialog has no buttons to find while it is open.
  await expect(missing).toHaveCount(0);
  await expect(page.getByRole("button", { name: "Publish", exact: true })).toHaveCount(0);
  const published = await api.get<WikiPage>(`/pages/${id}`);
  expect(published.state).toBe("published");
  expect(published.body).toContain("## Decision\n\nOur decision.");
});

test("publishes the text that is on the screen", async ({ page, api }) => {
  const project = await api.createProject();
  const fields = { body: "Old", state: "draft" };
  const wikiPage = await createPage(api, project, "Draft", fields);
  await page.goto(addressOf(project, wikiPage));
  await textOf(page).click();
  await page.keyboard.press("End");
  await page.keyboard.type(" and new");
  await page.getByRole("button", { name: "Publish", exact: true }).click();
  await expect(page.getByRole("button", { name: "Publish", exact: true })).toHaveCount(0);
  expect(await api.get(`/pages/${wikiPage.id}`)).toMatchObject({
    state: "published",
    body: "Old and new",
  });
});

test("finds Turkish text from the command menu of a board", async ({ page, api }) => {
  const project = await api.createProject();
  await api.createIssue(project, "Açılış");
  await createPage(api, project, "Işıklı tabela");
  await page.goto(`/w/${slug}/p/${project.key}/board`);
  await expect(page.getByText("Açılış")).toBeVisible();
  const main = page.getByRole("navigation", { name: "Main navigation" });
  await main.getByRole("button", { name: "Search" }).click();
  const search = page.getByRole("combobox", { name: "Search or jump to" });
  await search.fill("qxzvw");
  await expect(page.getByRole("status").filter({ hasText: "No results" })).toBeVisible();
  await search.fill("ışıklı");
  await expect(page.getByRole("option", { name: "Işıklı tabela" })).toHaveAttribute(
    "aria-selected",
    "true",
  );
  await search.press("Enter");
  await expect(page.getByRole("textbox", { name: "Title" })).toHaveValue("Işıklı tabela");
});

test("says in the search results that a page is in the workspace wiki", async ({ page }) => {
  await page.goto(`/w/${slug}/search?q=How we work&kind=page`);
  const hit = page.getByRole("button", { name: /How we work/ }).first();
  await expect(hit).toContainText("Workspace wiki");
  await expect(hit.locator("mark").first()).toHaveText("How");
});
