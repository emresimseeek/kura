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
