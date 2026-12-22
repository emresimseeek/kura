import { findOffEdges } from "./edges";
import { slug } from "./env";
import { screens } from "./screens";
import { expect, test } from "./test";

for (const width of [1440, 1024, 375]) {
  test.describe(`${width} px wide`, () => {
    test.use({ viewport: { width, height: 900 } });

    for (const path of screens) {
      test(`shares its edges: ${path}`, async ({ page }) => {
        await page.goto(path);
        await expect(page.getByRole("heading", { level: 1 }).first()).toHaveText(/\S/);
        await page.waitForLoadState("networkidle");

        const overflow = await page.evaluate(() => {
          const content = document.querySelector("#content");
          return {
            page: document.documentElement.scrollWidth - window.innerWidth,
            content: content ? content.scrollWidth - content.clientWidth : 0,
          };
        });
        expect(overflow.page, "the page scrolls sideways").toBeLessThanOrEqual(1);
        expect(overflow.content, "the content scrolls sideways").toBeLessThanOrEqual(1);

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
