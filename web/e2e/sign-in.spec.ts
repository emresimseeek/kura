import type { Page } from "@playwright/test";
import { member, password, slug } from "./env";
import { Api, expect, signedIn, signedOut, signIn, test } from "./test";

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

  test("a short link names nothing and leads back after the sign-in", async ({ page, browser }) => {
    const other = await signedIn(browser, member.email);
    const api = new Api(other.request);
    const id = await api.workspaceId();
    const projects = await api.get<{ key: string; name: string }[]>(`/workspaces/${id}/projects`);
    const key = projects.find((item) => item.name === "Tarnwick App")?.key;
    const link = await api.post<{ code: string }>("/short-links", {
      path: `/w/${slug}/p/${key}/board`,
    });
    await other.context().close();

    await page.goto(`/s/${link.code}`);
    await expect(page).toHaveURL(`/sign-in?redirect=%2Fs%2F${link.code}`);
    await page.getByLabel("Email").fill(member.email);
    await page.getByLabel("Password").fill(password);
    await page.getByRole("button", { name: "Sign in", exact: true }).click();
    await expect(page).toHaveURL(`/w/${slug}/p/${key}/board`);
  });
});

/** Fills a field the way scripts do, which React does not notice, and sends the form with Enter. */
async function fillAndSend(page: Page, label: string, value: string) {
  const field = page.getByLabel(label);
  await field.fill("typed before");
  await field.evaluate((input: HTMLInputElement, text) => {
    input.value = text;
    input.dispatchEvent(new Event("input", { bubbles: true }));
  }, value);
  await field.press("Enter");
}

test("a password link and the sign-in form send what their fields show", async ({
  api,
  browser,
}) => {
  const email = `reset.${Date.now()}@example.com`;
  const { url } = await api.post<{ url: string }>("/admin/users", { name: "Vera Lund", email });
  const guest = await (await browser.newContext({ storageState: signedOut })).newPage();
  await guest.goto(url);
  await fillAndSend(guest, "New password", "a filled password");
  await expect(guest.getByRole("status")).toContainText("The password is saved");

  await guest.getByRole("link", { name: "Back to sign-in" }).click();
  await guest.getByLabel("Email").fill(email);
  await fillAndSend(guest, "Password", "a filled password");
  await expect(guest).not.toHaveURL(/sign-in/);

  await guest.goto("/settings/security");
  await guest.getByLabel("Current password").fill("a filled password");
  await fillAndSend(guest, "New password", "another filled password");
  await expect(guest.getByRole("status")).toBeVisible();
  await guest.context().close();
  await (await signedIn(browser, email, "another filled password")).context().close();
});
