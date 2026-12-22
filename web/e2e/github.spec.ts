import { execFileSync, spawn } from "node:child_process";
import { once } from "node:events";
import { mkdtempSync, rmSync } from "node:fs";
import { tmpdir } from "node:os";
import { join, resolve } from "node:path";
import { createInterface } from "node:readline";
import { admin, onPostgres, password, slug, workspaceName } from "./env";
import { test as base, expect, loaded, signedOut } from "./test";

/** The program has a GitHub of its own, see test/github. Nothing here reaches the real one. */
const test = base.extend<{ github: string }>({
  github: [
    // biome-ignore lint/correctness/noEmptyPattern: Playwright reads the names from here.
    async ({}, use) => {
      const folder = mkdtempSync(join(tmpdir(), "kura-e2e-github-"));
      // KURA_E2E_GITHUB names a finished build of test/github, for where there is no Go or web app.
      const built = process.env.KURA_E2E_GITHUB;
      const binary = built ? resolve(built) : join(folder, "kura-github");
      if (!built) {
        execFileSync("go", ["build", "-o", binary, "./test/github"], {
          cwd: join(import.meta.dirname, "..", ".."),
          stdio: ["ignore", "ignore", "inherit"],
        });
      }
      const server = spawn(binary, {
        cwd: folder,
        stdio: ["ignore", "pipe", process.env.KURA_E2E_LOG ? "inherit" : "ignore"],
        env: {
          PATH: process.env.PATH,
          HOME: folder,
          KURA_ADDR: "127.0.0.1:0",
          KURA_DATA_DIR: join(folder, "data"),
        },
      });
      const ended = once(server, "exit");
      const lines = createInterface({ input: server.stdout });
      const [address] = await Promise.race([
        once(lines, "line") as Promise<string[]>,
        ended.then((): string[] => []),
      ]);
      try {
        if (!address) throw new Error("The server beside the invented GitHub did not start");
        await use(address);
      } finally {
        server.kill("SIGTERM");
        await ended;
        rmSync(folder, { recursive: true, force: true });
      }
    },
    { timeout: 120_000 },
  ],
  baseURL: ({ github }, use) => use(github),
  storageState: signedOut,
});

test.skip(onPostgres, "The program has a SQLite of its own");

test("connects GitHub, takes over its releases and issues, and decides about those of strangers", async ({
  page,
  api,
}) => {
  test.slow();
  await page.goto("/");
  await page.getByLabel("Name", { exact: true }).fill(admin.name);
  await page.getByLabel("Email").fill(admin.email);
  await page.getByLabel("Password").fill(password);
  await page.getByLabel("Workspace name").fill(workspaceName);
  await page.getByRole("button", { name: "Create account" }).click();
  await expect(page).toHaveURL(`/w/${slug}`);

  // The titles and branches at the invented GitHub have the keys of these.
  const workspace = await api.workspaceId();
  const { id } = await api.post<{ id: string }>(`/workspaces/${workspace}/projects`, {
    name: "Rocket",
    key: "ROC",
  });
  for (const title of ["Show the stock", "Find by number", "Pay with an invoice", "Export"]) {
    await api.post(`/projects/${id}/issues`, { title });
  }
  const rounding = await api.post<{ key: string }>(`/projects/${id}/issues`, {
    title: "Round the totals",
  });
  const token = await (await page.request.get("/test/token")).text();

  await page.goto(`/settings/w/${slug}/github`);
  await loaded(page);
  await page.getByRole("button", { name: "Connect GitHub" }).first().click();
  await page.getByRole("button", { name: "Use a token instead" }).click();
  await page.getByLabel("Token", { exact: true }).fill(token);
  await page.getByRole("button", { name: "Connect", exact: true }).click();
  await expect(page.getByRole("status").filter({ hasText: "nova-works" })).toBeVisible();

  await page.goto(`/settings/w/${slug}/p/ROC/code`);
  await loaded(page);
  await page.getByRole("button", { name: "Connect repository" }).first().click();
  await page.getByRole("button", { name: /^Repository:/ }).click();
  await page.getByRole("option", { name: "nova-works/rocket" }).click();
  await expect(page.getByText("2 releases found.")).toBeVisible();
  await page.getByRole("button", { name: "Connect", exact: true }).click();
  await expect(page.getByRole("dialog", { name: "Connect repository" })).toBeHidden();

  // They are read in the background and appear by themselves.
  await page.goto(`/w/${slug}/p/ROC/releases`);
  const versions = page.getByRole("list", { name: "Released" }).getByRole("listitem");
  await expect(versions).toHaveCount(2, { timeout: 30_000 });
  await expect(versions.first()).toContainText("Find it by number");

  const change = page
    .getByRole("list", { name: "Since v1.1.0" })
    .getByRole("listitem")
    .filter({ hasText: "Totals are rounded once" });
  await expect(change).toBeVisible({ timeout: 30_000 });
  await change.getByRole("button", { name: /^Link #\d+ to an issue$/ }).click();
  await page.getByRole("option", { name: new RegExp(rounding.key) }).click();
  await expect(change.getByRole("link", { name: rounding.key })).toBeVisible();

  // One of the rows ends with two issues, and the authors stand below each other all the same.
  const authors = page.getByText(/^(ada|lin)$/);
  const ends = await authors.evaluateAll((all) =>
    all.map((author) => author.getBoundingClientRect().right.toFixed(1)),
  );
  expect(ends.length).toBeGreaterThan(2);
  expect(new Set(ends).size).toBe(1);

  await page.getByRole("link", { name: "v1.1.0" }).click();
  await expect(page.getByRole("heading", { name: "v1.1.0", level: 1 })).toBeVisible();
  const there = page.getByRole("link", { name: "On GitHub", exact: true });
  await expect(there).toBeVisible();
  expect((await there.boundingBox())?.height).toBeGreaterThanOrEqual(24);
  await expect(page.getByText("Search finds products by their number.")).toBeVisible();

  // The title at GitHub stands below the name and does not move it off the line of the buttons.
  await expect(page.getByText("Find it by number", { exact: true })).toBeVisible();
  const centers = await page.locator("[data-release-head]").evaluate((head) =>
    [...head.querySelectorAll("h1, button")].map((part) => {
      const { top, height } = part.getBoundingClientRect();
      return Math.round(top + height / 2);
    }),
  );
  expect(centers.length).toBeGreaterThan(1);
  expect(new Set(centers).size).toBe(1);

  await page.goto(`/settings/w/${slug}/p/ROC/code`);
  await loaded(page);
  await page.getByRole("button", { name: "Take over issues" }).click();
  await page.getByRole("button", { name: "Take over 3 issues" }).click();
  // The other two wait for a look.
  await expect(page.getByText(/^1 issue taken over/)).toBeVisible({ timeout: 30_000 });

  await page.goto(`/w/${slug}/p/ROC/list`);
  await expect(page.getByRole("link", { name: "Pay in two parts" })).toBeVisible();
  await page.getByRole("link", { name: "2 issues from GitHub wait for a look" }).click();
  // The newest comes first.
  await expect(page.getByRole("heading", { name: "Where is my order" })).toBeVisible();
  await page.getByRole("button", { name: "Decline", exact: true }).click();
  await expect(page.getByRole("heading", { name: "Dark theme for the till" })).toBeVisible();
  await page.getByRole("button", { name: "Accept", exact: true }).click();
  await expect(page.getByText(/is in the project now$/)).toBeVisible();
  await expect(page.getByText("Nothing waits", { exact: true })).toBeVisible();

  await page.goto(`/w/${slug}/p/ROC/list`);
  const inside = page.getByRole("link", { name: "Dark theme for the till" });
  await expect(inside).toBeVisible();
  await expect(page.getByRole("link", { name: "Where is my order" })).toBeHidden();
  await inside.click();
  await expect(page.getByText("mirelle opened it")).toBeVisible();
});
