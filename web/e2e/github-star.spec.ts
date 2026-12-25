import { origin, slug } from "./env";
import { expect, test } from "./test";

const repoUrl = "https://github.com/emresimseeek/kura";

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
    await expect(link).toHaveAttribute("href", repoUrl);
    await expect(link).toHaveAttribute("target", "_blank");
    await expect(link).toHaveAttribute("rel", "noopener noreferrer");

    const trashBefore = await trash.boundingBox();
    const linkBox = await link.boundingBox();
    expect(trashBefore).not.toBeNull();
    expect(linkBox).not.toBeNull();
    if (trashBefore && linkBox) {
      expect(linkBox.y).toBeGreaterThan(trashBefore.y);
    }

    await page.getByRole("button", { name: "Hide Star on GitHub link" }).click();
    await expect(link).toHaveCount(0);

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
    await toggle.click();
    await expect(toggle).toBeChecked();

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
