import { screens } from "./screens";
import { expect, loaded, test } from "./test";

for (const path of screens) {
  test(`opens ${path}`, async ({ page }) => {
    const refused: string[] = [];
    page.on("response", (response) => {
      if (response.status() >= 400) refused.push(`${response.status()} ${response.url()}`);
    });
    await page.goto(path);
    await expect(page.getByRole("heading", { level: 1 }).first()).toHaveText(/\S/);
    await loaded(page);
    expect(refused).toEqual([]);
  });
}

test("shows where the focus is only to those who walk by keyboard", async ({ page }) => {
  await page.goto(screens[0] ?? "/");
  await loaded(page);
  const account = page.getByRole("button", { name: /^Account menu/ });
  const focused = account.and(page.locator(":focus"));

  await account.click();
  await expect(page.getByRole("menu")).toBeVisible();
  await page.keyboard.press("Escape");
  await expect(focused).toHaveCSS("box-shadow", "none");

  await page.keyboard.press("Shift+Tab");
  await expect(account).not.toBeFocused();
  await page.keyboard.press("Tab");
  await expect(focused).toHaveCSS("box-shadow", /0px 0px 0px 2px inset/);
});
