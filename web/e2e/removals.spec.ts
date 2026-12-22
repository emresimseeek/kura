import type { Browser, Page } from "@playwright/test";
import { origin, password, slug } from "./env";
import { Api, expect, signedOut, test } from "./test";

// What people do rarely, and mostly cannot take back.

/** A window of somebody new in the workspace, whose inbox and settings no other test uses. */
async function newcomer(browser: Browser, api: Api, name: string): Promise<[Page, Api]> {
  const email = `${name.toLowerCase()}.${Date.now()}@example.com`;
  const { url } = await api.post<{ url: string }>(
    `/workspaces/${await api.workspaceId()}/invitations`,
    { email, role: "member" },
  );
  const context = await browser.newContext({ baseURL: origin, storageState: signedOut });
  const own = new Api(context.request);
  await own.post("/auth/register", { name, email, password, invite: url.split("/").at(-1) });
  return [await context.newPage(), own];
}

const newWorkspace = (api: Api, name: string) =>
  api.post<{ id: string; slug: string; name: string }>("/workspaces", { name });

test("writes, changes and deletes a page template", async ({ page, api }) => {
  const workspace = await newWorkspace(api, `Templates ${Date.now()}`);
  const templates = () =>
    api.get<{ name: string; body: string }[]>(`/workspaces/${workspace.id}/templates`);
  const row = (name: string) => page.getByRole("listitem").filter({ hasText: name });
  await page.goto(`/settings/w/${workspace.slug}/templates`);
  await page.getByRole("button", { name: "New template" }).first().click();
  const create = page.getByRole("dialog", { name: "New template" });
  await create.getByLabel("Name").fill("Tasting notes");
  await create.getByRole("textbox", { name: "Text" }).click();
  await page.keyboard.type("## Aroma");
  await page.keyboard.press("Enter");
  await page.keyboard.type("Say what you smell");
  await create.getByRole("button", { name: "Save template" }).click();
  await expect(create).toHaveCount(0);
  await expect(row("Tasting notes")).toBeVisible();
  const saved = (await templates()).find((template) => template.name === "Tasting notes");
  expect(saved?.body.trim()).toMatch(/^## Aroma\n+Say what you smell$/);

  await row("Tasting notes").getByRole("button", { name: "Edit" }).click();
  const edit = page.getByRole("dialog", { name: "Edit template" });
  await expect(edit.getByText("Say what you smell")).toBeVisible();
  await edit.getByLabel("Name").fill("Cupping notes");
  await edit.getByRole("button", { name: "Save template" }).click();
  await expect(edit).toHaveCount(0);

  await row("Cupping notes").getByRole("button", { name: "Delete" }).click();
  await page.getByRole("alertdialog").getByRole("button", { name: "Delete" }).click();
  await expect(row("Cupping notes")).toHaveCount(0);
  // The row goes away before the server has answered.
  const names = async () => (await templates()).map((template) => template.name);
  await expect.poll(names).not.toContain("Cupping notes");
  expect(await names()).not.toContain("Tasting notes");
});

test("archives everything that is done", async ({ page, api }) => {
  const project = await api.createProject();
  const { statuses } = await api.get<{ statuses: { id: string; category: string }[] }>(
    `/projects/${project.id}`,
  );
  const done = statuses.find((status) => status.category === "done")?.id;
  for (const title of ["Clean the hopper", "Weigh the beans"]) {
    await api.createIssue(project, title, { status_id: done });
  }
  await api.createIssue(project, "Order cups");
  await page.goto(`/w/${slug}/p/${project.key}/board`);
  await page.getByRole("button", { name: "Actions for Done" }).click();
  await page.getByRole("menuitem", { name: "Archive all issues here" }).click();
  const ask = page.getByRole("alertdialog", { name: "Archive everything in Done?" });
  await expect(ask.getByText(/^2 issues go/)).toBeVisible();
  await ask.getByRole("button", { name: "Archive all" }).click();
  await expect(ask).toHaveCount(0);
  await expect(page.getByRole("link", { name: /Clean the hopper/ })).toHaveCount(0);
  await expect(page.getByRole("link", { name: /Order cups/ })).toBeVisible();
  const issues = `/workspaces/${await api.workspaceId()}/issues?project_id=${project.id}`;
  expect(await api.get(`${issues}&archived=true`)).toMatchObject({ total: 2 });
  expect(await api.get(issues)).toMatchObject({ total: 1 });
});

test("moves a project to another workspace and deletes it there", async ({ page, api }) => {
  const project = await api.createProject();
  const issue = await api.createIssue(project, "Count the bags");
  const target = await newWorkspace(api, `Second ${project.key}`);
  await page.goto(`/settings/w/${slug}/p/${project.key}/general`);
  const main = page.getByRole("main");
  await main.getByRole("combobox", { name: "Workspace" }).click();
  await page.getByRole("option", { name: target.name }).click();
  await page.getByLabel("New key").fill("BAGS");
  await page.getByRole("button", { name: "Move project" }).click();
  const move = page.getByRole("alertdialog", { name: `Move ${project.name} to ${target.name}?` });
  await move.getByRole("button", { name: "Move project" }).click();
  await expect(page).toHaveURL(`/settings/w/${target.slug}/p/BAGS/general`);
  await expect(page.getByText(`${project.name} is now in ${target.name}`)).toBeVisible();
  expect(await api.get(`/issues/${issue.id}`)).toMatchObject({ key: "BAGS-1" });

  await page.getByRole("button", { name: "Delete project" }).click();
  const ask = page.getByRole("alertdialog", { name: "Delete project" });
  const confirm = ask.getByRole("button", { name: "Delete project" });
  await expect(confirm).toBeDisabled();
  await ask.getByLabel(`Type ${project.name} to confirm`).fill(project.name);
  await confirm.click();
  await expect(page).toHaveURL(`/settings/w/${target.slug}/general`);
  await expect.poll(() => api.get(`/workspaces/${target.id}/projects`)).toEqual([]);
  await expect(page.getByRole("link", { name: project.name })).toHaveCount(0);
});

test("deletes a workspace", async ({ page, api }) => {
  const workspace = await newWorkspace(api, `Closing ${Date.now()}`);
  await page.goto(`/settings/w/${workspace.slug}/general`);
  await page.getByRole("button", { name: "Delete workspace" }).click();
  const ask = page.getByRole("alertdialog", { name: "Delete workspace" });
  await ask.getByLabel(`Type ${workspace.name} to confirm`).fill(workspace.name);
  await ask.getByRole("button", { name: "Delete workspace" }).click();
  await expect(page).not.toHaveURL(/settings/);
  await expect(page.getByRole("heading", { level: 1 })).toBeVisible();
  const left = await api.get<{ id: string }[]>("/workspaces");
  expect(left.map((item) => item.id)).not.toContain(workspace.id);
  await page.goto(`/w/${workspace.slug}`);
  await expect(page.getByText("Page not found")).toBeVisible();
});

test("deletes an account and signs out", async ({ api, browser }) => {
  const [page, own] = await newcomer(browser, api, "Leaving");
  await page.goto("/settings/profile");
  await page.getByRole("button", { name: "Delete account" }).click();
  const ask = page.getByRole("alertdialog", { name: "Delete account" });
  await ask.getByLabel("Current password").fill("a wrong password");
  await ask.getByRole("button", { name: "Delete account" }).click();
  await expect(ask.getByRole("alert")).toBeVisible();
  await ask.getByLabel("Current password").fill(password);
  await ask.getByRole("button", { name: "Delete account" }).click();
  await expect(page).toHaveURL(/sign-in/);
  await expect(own.get("/me")).rejects.toThrow("401");
  await page.context().close();
});

test("empties the inbox through its menu", async ({ api, browser }) => {
  const [page, own] = await newcomer(browser, api, "Mailbox");
  const me = await own.get<{ id: string }>("/me");
  const project = await api.createProject();
  const entry = (title: string) => page.getByRole("listitem").filter({ hasText: title });
  for (const title of ["Read this", "Leave this"]) {
    await api.createIssue(project, title, { assignee_id: me.id });
  }
  await page.goto(`/w/${slug}/inbox`);
  await entry("Read this").hover();
  await entry("Read this").getByRole("button", { name: "Mark as read" }).click();
  const empty = async (what: string) => {
    await page.getByRole("button", { name: "Actions for the inbox" }).click();
    await page.getByRole("menuitem", { name: what }).click();
    await page
      .getByRole("alertdialog", { name: what })
      .getByRole("button", { name: "Delete" })
      .click();
  };
  await empty("Delete read");
  await expect(entry("Read this")).toHaveCount(0);
  await expect(entry("Leave this")).toBeVisible();
  await empty("Delete all");
  await expect(page.getByText("Your inbox is empty")).toBeVisible();
  expect(await own.get("/me/notifications")).toMatchObject({ items: [], unread: 0 });
  await page.context().close();
});

test("replaces the address of the calendar feed", async ({ api, browser }) => {
  const [page] = await newcomer(browser, api, "Calendar");
  await page.goto("/settings/calendar");
  await page.getByRole("button", { name: "Create feed address" }).click();
  const address = page.getByRole("textbox", { name: "Feed address" });
  await expect(address).toBeVisible();
  const first = await address.inputValue();
  expect((await page.request.get(first)).headers()["content-type"]).toContain("text/calendar");

  await page.getByRole("button", { name: "Replace address" }).click();
  await page
    .getByRole("alertdialog", { name: "Replace address" })
    .getByRole("button", { name: "Replace address" })
    .click();
  await expect(address).not.toHaveValue(first);
  expect((await page.request.get(first)).status()).toBe(404);
  const second = await address.inputValue();
  expect((await page.request.get(second)).status()).toBe(200);

  await page.getByRole("button", { name: "Delete feed" }).click();
  await page.getByRole("alertdialog").getByRole("button", { name: "Delete feed" }).click();
  await expect(page.getByRole("button", { name: "Create feed address" })).toBeVisible();
  expect((await page.request.get(second)).status()).toBe(404);
  await page.context().close();
});
