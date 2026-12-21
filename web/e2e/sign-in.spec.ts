import { member, slug } from "./env";
import { expect, signedOut, signIn, test } from "./test";

test.describe("without a session", () => {
  test.use({ storageState: signedOut });

  test("a member signs in and sees the projects", async ({ page }) => {
    await page.goto(`/w/${slug}/projects`);
    await expect(page).toHaveURL(/\/sign-in/);
    await signIn(page, member.email);
    await page.goto(`/w/${slug}/projects`);
    await expect(page.getByRole("heading", { level: 1, name: "Projects" })).toBeVisible();
    await expect(page.getByRole("main").getByText("Tarnwick App")).toBeVisible();
  });
});
