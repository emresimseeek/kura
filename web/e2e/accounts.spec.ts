import { createHmac } from "node:crypto";
import type { Page } from "@playwright/test";
import { password, slug } from "./env";
import { type Api, expect, signedOut, test } from "./test";

/** The code an authenticator app shows. */
function code(secret: string, at = Date.now()) {
  const alphabet = "ABCDEFGHIJKLMNOPQRSTUVWXYZ234567";
  const bits = [...secret.replaceAll(/[\s=]/g, "")]
    .map((letter) => alphabet.indexOf(letter).toString(2).padStart(5, "0"))
    .join("");
  const key = Buffer.from((bits.match(/.{8}/g) ?? []).map((byte) => Number.parseInt(byte, 2)));
  const counter = Buffer.alloc(8);
  counter.writeBigInt64BE(BigInt(Math.floor(at / 30_000)));
  const hash = createHmac("sha1", key).update(counter).digest();
  const start = (hash.at(-1) ?? 0) & 15;
  return String((hash.readUInt32BE(start) & 0x7fffffff) % 1e6).padStart(6, "0");
}

const address = (name: string) => `${name}.${Date.now()}@example.com`;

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

test("signs in with a second factor and with a recovery code", async ({ page, browser }) => {
  const email = address("careful");
  const guest = await (await browser.newContext({ storageState: signedOut })).newPage();
  await join(page, guest, email, "Member");

  await guest.goto("/settings/security");
  await guest.getByRole("button", { name: "Turn on two-factor" }).click();
  const dialog = guest.getByRole("dialog");
  await dialog.getByLabel("Current password").fill(password);
  await dialog.getByRole("button", { name: "Turn on two-factor" }).click();
  await expect(dialog.getByRole("img")).toBeVisible();
  const secret = await dialog.getByRole("textbox", { name: "Key" }).inputValue();
  await dialog.getByLabel("Code").fill(code(secret));
  await dialog.getByRole("button", { name: /Confirm/ }).click();
  await expect(dialog.getByRole("listitem")).toHaveCount(10);
  const recovery = (await dialog.getByRole("listitem").first().textContent()) ?? "";
  await dialog.getByRole("button", { name: "Done" }).click();

  const signIn = async (second: string) => {
    await guest.context().clearCookies();
    await guest.goto("/sign-in");
    await guest.getByLabel("Email").fill(email);
    await guest.getByLabel("Password").fill(password);
    await guest.getByRole("button", { name: "Sign in", exact: true }).click();
    await guest.getByLabel(/code/i).fill(second);
    await guest.getByRole("button", { name: "Sign in", exact: true }).click();
  };
  // A code works once, so the next one is needed. The server accepts it 30 seconds early.
  await signIn(code(secret, Date.now() + 30_000));
  await expect(guest).toHaveURL(`/w/${slug}`);
  await signIn(recovery);
  await expect(guest).toHaveURL(`/w/${slug}`);
  await signIn(recovery);
  await expect(guest.getByRole("alert")).toHaveText("The code is not right.");
  await guest.context().close();
});
