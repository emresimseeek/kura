import { forms, look } from "./look";
import { guestScreens, screens } from "./screens";
import { expect, loaded, signedOut, test } from "./test";

for (const { name, tag, sizes } of forms) {
  test.describe(name, { tag }, () => {
    for (const path of screens) {
      test(`opens ${path}`, async ({ page }) => {
        const refused: string[] = [];
        page.on("response", (response) => {
          if (response.status() >= 400) refused.push(`${response.status()} ${response.url()}`);
        });
        await look(page, path, sizes);
        if (path.endsWith("/whats-new")) {
          // Ensure CI checks the real list, not the empty state.
          await expect(
            page.getByRole("heading", { level: 3 }).first(),
            "/whats-new shows release entries",
          ).toBeVisible();
        }
        expect(refused, `${path} asks for something that is refused`).toEqual([]);
      });
    }

    test("opens a public project", async ({ page, api }) => {
      const project = await api.createProject({ visibility: "public" });
      for (let number = 1; number <= 12; number++) {
        await api.createIssue(project, `Order cups ${number}`);
      }
      await look(page, `/public/${project.id}`, sizes);
      await look(page, `/public/${project.id}?view=list`, sizes);
    });

    test.describe("without a session", () => {
      test.use({ storageState: signedOut });
      for (const path of guestScreens) {
        test(`opens ${path}`, ({ page }) => look(page, path, sizes));
      }
    });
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
