import { origin, slug } from "./env";
import { expect, test } from "./test";

test("Star on GitHub link is plain, hides across reloads, and returns from Preferences", async ({
  page,
}) => {
  const external: string[] = [];
  page.on("request", (request) => {
    if (request.url().includes("github.com")) external.push(request.url());
  });

  try {
    await page.goto(`/w/${slug}`);
    const trash = page.getByRole("link", { name: "Trash" });
    const link = page.getByRole("link", { name: "Star on GitHub" });
    await expect(link).toBeVisible();

    const trashBefore = await trash.boundingBox();
    const linkBox = await link.boundingBox();
    expect(trashBefore).not.toBeNull();
    expect(linkBox).not.toBeNull();
    if (trashBefore && linkBox) {
      expect(linkBox.y).toBeGreaterThan(trashBefore.y);
    }

    const hiddenStar = page.waitForResponse(
      (response) =>
        response.request().method() === "PATCH" &&
        new URL(response.url()).pathname === "/api/v1/me",
    );
    await page.getByRole("button", { name: "Hide Star on GitHub link" }).click();
    await expect(link).toHaveCount(0);
    expect((await hiddenStar).ok()).toBe(true);

    const trashAfter = await trash.boundingBox();
    expect(trashAfter).not.toBeNull();
    if (trashBefore && trashAfter) {
      expect(trashAfter.x).toBe(trashBefore.x);
      expect(trashAfter.width).toBe(trashBefore.width);
    }

    await page.reload();
    await expect(trash).toBeVisible();
    await expect(page.getByRole("link", { name: "Star on GitHub" })).toHaveCount(0);

    await page.goto("/settings/preferences");
    const toggle = page.getByRole("switch", { name: /Show Star on GitHub link/ });
    await expect(toggle).not.toBeChecked();
    const savedStar = page.waitForResponse(
      (response) =>
        response.request().method() === "PATCH" &&
        new URL(response.url()).pathname === "/api/v1/me",
    );
    await toggle.click();
    await expect(toggle).toBeChecked();
    expect((await savedStar).ok()).toBe(true);

    await page.goto(`/w/${slug}`);
    await page.reload();
    await expect(page.getByRole("link", { name: "Star on GitHub" })).toBeVisible();
    expect(external).toEqual([]);
  } finally {
    await page.request.patch("/api/v1/me", {
      data: { show_github_star: true },
      headers: { origin },
    });
  }
});
