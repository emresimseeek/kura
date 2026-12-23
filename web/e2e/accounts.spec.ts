import { randomUUID } from "node:crypto";
import type { Page } from "@playwright/test";
import { password, slug } from "./env";
import { type Api, expect, signedOut, test } from "./test";

// Two tests may ask in the same millisecond, and a second invitation ends the link of the first.
const address = (name: string) => `${name}.${randomUUID()}@example.com`;

/** Invites someone through the form and lets them join in a new window. */
async function join(page: Page, guest: Page, email: string, role: string) {
  await page.goto(`/settings/w/${slug}/members`);
  await page.getByRole("button", { name: "Invite person" }).click();
  const dialog = page.getByRole("dialog");
  await dialog.getByLabel("Email").fill(email);
  await dialog.getByRole("combobox", { name: "Role" }).click();
  await page.getByRole("option", { name: role }).click();
  await dialog.getByRole("button", { name: "Invite person" }).click();
  const link = await dialog.getByRole("textbox", { name: /link/i }).inputValue();

  await guest.goto(link);
  await guest.getByLabel("Name", { exact: true }).fill("Vera Lund");
  await guest.getByLabel("Password").fill(password);
  await guest.getByRole("button", { name: /join/i }).click();
  await expect(guest).toHaveURL(`/w/${slug}`);
}

const readIssue = (api: Api, key: string) => api.get<{ priority: string }>(`/issues/${key}`);

test("an invited viewer reads everything and changes nothing", async ({ page, api, browser }) => {
  const project = await api.createProject();
  const issue = await api.createIssue(project, "Order more filters");
  const guest = await (await browser.newContext({ storageState: signedOut })).newPage();
  await join(page, guest, address("viewer"), "Viewer");

  await guest.goto(`/w/${slug}/p/${project.key}/board`);
  await expect(guest.getByRole("link", { name: /Order more filters/ })).toBeVisible();
  await expect(guest.getByRole("button", { name: /New issue/ })).toHaveCount(0);
  await guest.getByRole("button", { name: "Close sidebar" }).click();
  await expect(guest.getByRole("button", { name: "Open sidebar" })).toBeVisible();
  await expect(guest.getByRole("button", { name: /New issue/ })).toHaveCount(0);
  await guest.keyboard.press("c");
  await expect(guest.getByRole("dialog")).toHaveCount(0);

  await guest.goto(`/w/${slug}/issue/${issue.key}`);
  await expect(guest.getByRole("heading", { level: 1 })).toContainText("Order more filters");
  await expect(guest.getByRole("button", { name: /^Priority:/ })).toHaveCount(0);
  await expect(guest.getByRole("button", { name: "Add comment" })).toHaveCount(0);
  const refused = await guest.request.patch(`/api/v1/issues/${issue.id}`, {
    data: { priority: "high" },
    headers: { origin: new URL(guest.url()).origin },
  });
  expect(refused.status()).toBe(403);
  expect((await readIssue(api, issue.key)).priority).toBe("none");
  await guest.context().close();
});
