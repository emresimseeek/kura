import type { Page } from "@playwright/test";
import { findOffEdges, findOffFrame } from "./edges";
import { slug } from "./env";
import { guestScreens, screens } from "./screens";
import { expect, signedOut, test } from "./test";

for (const [width, height] of [
  [1440, 900],
  [1920, 960],
  [1024, 700],
  [375, 812],
  [812, 375],
] as const) {
  test.describe(`${width} x ${height} px`, () => {
    test.use({ viewport: { width, height } });

    const staysStill = async (page: Page, path: string) => {
      await page.goto(path);
      await expect(page.getByRole("main")).toHaveText(/\S/);
      await page.waitForLoadState("networkidle");
      expect(await page.evaluate(findOffFrame)).toEqual([]);
    };

    for (const path of screens) {
      test(`the window does not scroll: ${path}`, ({ page }) => staysStill(page, path));
    }

    test("the window does not scroll: a public project", async ({ page, api }) => {
      const project = await api.createProject({ visibility: "public" });
      for (let number = 1; number <= 12; number++) {
        await api.createIssue(project, `Order cups ${number}`);
      }
      await staysStill(page, `/public/${project.id}`);
      await staysStill(page, `/public/${project.id}?view=list`);
    });

    test.describe("without a session", () => {
      test.use({ storageState: signedOut });
      for (const path of guestScreens) {
        test(`the window does not scroll: ${path}`, ({ page }) => staysStill(page, path));
      }
    });
  });
}

test("the facts of an issue stay while its text scrolls", async ({ page, api }) => {
  await page.setViewportSize({ width: 1440, height: 900 });
  const project = await api.createProject();
  const description = "A line about cups.\n\n".repeat(60);
  const issue = await api.createIssue(project, "Order cups", { description });
  await page.goto(`/w/${slug}/issue/${issue.key}`);
  const fact = page.getByRole("button", { name: /^Status:/ });
  const before = await fact.boundingBox();
  const title = page.getByRole("textbox", { name: "Title" });
  await expect(title).toBeInViewport();
  await page.getByText("A line about cups.").first().hover();
  await page.mouse.wheel(0, 1000);
  await expect(title).not.toBeInViewport();
  expect(await fact.boundingBox()).toEqual(before);
});

for (const width of [1440, 1024, 375]) {
  test.describe(`${width} px wide`, () => {
    test.use({ viewport: { width, height: 900 } });

    for (const path of screens) {
      test(`shares its edges: ${path}`, async ({ page }) => {
        await page.goto(path);
        await expect(page.getByRole("heading", { level: 1 }).first()).toHaveText(/\S/);
        await page.waitForLoadState("networkidle");

        expect(await page.evaluate(findOffFrame)).toEqual([]);
        expect(await page.evaluate(findOffEdges)).toEqual([]);
      });
    }

    test("shares its edges: an open wiki page", async ({ page, api }) => {
      const project = await api.createProject();
      const issue = await api.createIssue(project, "Order cups");
      const create = (title: string, fields: object) =>
        api.post<{ id: string }>(`/spaces/${project.space_id}/pages`, { title, ...fields });
      const guide = await create("Guide", {});
      const body = `## Plan\n\nSee ${issue.key} and [the guide](/p/${guide.id}).\n\n### Details\n`;
      const open = await create("Launch", { parent_id: guide.id, body, state: "draft" });
      await page.goto(`/w/${slug}/p/${project.key}/wiki/${open.id}`);
      await expect(page.getByRole("region", { name: "Linked issues" })).toBeVisible();
      await page.waitForLoadState("networkidle");
      expect(await page.evaluate(findOffEdges)).toEqual([]);
    });
  });
}

for (const width of [1440, 375]) {
  test(`long names keep to their place, ${width} px wide`, async ({ page, api }) => {
    await page.setViewportSize({ width, height: 900 });
    const name = "Vatandaş İletişim Merkezi ve Çağrı Yönetim Sisteminin Yenilenmesi";
    const project = await api.createProject({ name, sprints_enabled: true });
    const sprint = await api.post<{ id: string }>(`/projects/${project.id}/sprints`, {
      name: `Sprint ${name}`,
    });
    const dates = { start_date: "2026-12-14", end_date: "2026-12-27" };
    await api.post(`/sprints/${sprint.id}/start`, dates);
    await page.goto(`/w/${slug}/p/${project.key}/reports`);
    await expect(page.getByRole("heading", { name: "Burndown" })).toBeVisible();
    await page.waitForLoadState("networkidle");
    const overflow = () =>
      page.evaluate(() => document.documentElement.scrollWidth - window.innerWidth);
    expect(await overflow(), "the page scrolls sideways").toBeLessThanOrEqual(1);
    expect(await page.evaluate(findOffEdges)).toEqual([]);

    if (width < 768) await page.getByRole("button", { name: "Open sidebar" }).click();
    const nav = await page.getByRole("navigation", { name: "Main navigation" }).boundingBox();
    const pages = { name: `Show the pages of ${name}`, expanded: true };
    const fold = await page.getByRole("button", pages).boundingBox();
    if (!nav || !fold) throw new Error("The sidebar is not there");
    expect(fold.x + fold.width).toBeLessThanOrEqual(nav.x + nav.width);
  });
}
