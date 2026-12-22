import { findOffEdges } from "./edges";
import { screens } from "./screens";
import { expect, test } from "./test";

for (const width of [1440, 375]) {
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
  });
}
