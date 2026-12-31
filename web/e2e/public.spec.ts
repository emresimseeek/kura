import { admin } from "./env";
import { Api, expect, signedIn, signedOut, test } from "./test";

test.use({ storageState: signedOut });

test("a visitor reads a public wiki and its release notes without a failed call", async ({
  page,
  browser,
}) => {
  const manager = await signedIn(browser, admin.email);
  const api = new Api(manager.request);
  const project = await api.createProject();
  const create = (title: string, fields: object = {}) =>
    api.post<{ id: string }>(`/spaces/${project.space_id}/pages`, { title, ...fields });
  const secret = await create("Secret plans", { state: "draft" });
  const guide = await create("Guide");
  const setup = await create("Setup", { parent_id: guide.id, body: "Plug it in." });
  await api.patch(`/pages/${guide.id}`, {
    body: `See [the setup](/p/${setup.id}) and [Secret plans](/p/${secret.id}).`,
  });
  await api.patch(`/spaces/${project.space_id}`, { public_wiki: true });
  await api.post(`/projects/${project.id}/releases`, {
    name: "v1.0.0",
    state: "released",
    notes: "Faster search.",
  });
  await api.patch(`/projects/${project.id}`, { public_release_notes: true });
  await manager.context().close();

  const asked: string[] = [];
  const refused: string[] = [];
  page.on("request", (request) => {
    const { pathname } = new URL(request.url());
    if (pathname.startsWith("/api/")) asked.push(pathname);
  });
  page.on("response", (response) => {
    if (response.status() >= 400) refused.push(`${response.status()} ${response.url()}`);
  });
  page.on("websocket", (socket) => asked.push(new URL(socket.url()).pathname));

  const title = (name: string) => page.getByRole("heading", { level: 1, name });
  await page.goto(`/public/spaces/${project.space_id}`);
  // A pointer on the way to the sign-in must not ask for an account either.
  await page.getByRole("link", { name: "Sign in", exact: true }).hover();
  await page.getByRole("link", { name: "Sign in", exact: true }).focus();
  // Beside the list the wiki starts with its first page.
  await expect(title("Guide")).toBeVisible();
  await expect(page.getByText("Secret plans")).toHaveCount(0);
  const tree = page.getByRole("navigation", { name: "Pages" });
  await tree.getByRole("link", { name: "Setup" }).focus();
  await page.keyboard.press("Enter");
  await expect(title("Setup")).toBeVisible();
  await expect(page.getByText("Plug it in.")).toBeVisible();

  await page.setViewportSize({ width: 375, height: 812 });
  await page.getByRole("button", { name: "Pages" }).click();
  await page.getByRole("dialog").getByRole("link", { name: "Guide" }).click();
  await expect(title("Guide")).toBeVisible();
  await expect(page.getByRole("dialog")).toHaveCount(0);
  await expect(page.getByRole("link", { name: "the setup" })).toHaveAttribute(
    "href",
    `/public/spaces/${project.space_id}/pages/${setup.id}`,
  );

  await page.goto(`/public/${project.id}/releases`);
  await expect(page.getByRole("heading", { level: 2, name: "v1.0.0" })).toBeVisible();
  await page.getByRole("link", { name: "v1.0.0", exact: true }).click();
  await expect(title("v1.0.0")).toBeVisible();
  await expect(page.getByText("Faster search.")).toBeVisible();

  expect(refused).toEqual([]);
  expect(asked.filter((path) => !/^\/api\/v1\/(instance$|public\/)/.test(path))).toEqual([]);

  // What is private says so, and leads to the sign-in.
  await page.goto(`/public/spaces/${project.space_id}/pages/${guide.id}`);
  await page.getByRole("link", { name: "Sign in to view page" }).click();
  await expect(page.getByRole("button", { name: "Sign in", exact: true })).toBeVisible();
});
