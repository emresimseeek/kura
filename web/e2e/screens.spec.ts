import { screens } from "./screens";
import { expect, test } from "./test";

for (const path of screens) {
  test(`opens ${path}`, async ({ page }) => {
    const refused: string[] = [];
    page.on("response", (response) => {
      if (response.status() >= 400) refused.push(`${response.status()} ${response.url()}`);
    });
    await page.goto(path);
    await expect(page.getByRole("heading", { level: 1 }).first()).toHaveText(/\S/);
    await page.waitForLoadState("networkidle");
    expect(refused).toEqual([]);
  });
}
