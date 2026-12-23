import type { Page } from "@playwright/test";
import { drawn, findOffEdges, findOffFrame } from "./edges";
import { onPostgres } from "./env";
import { expect, loaded, test } from "./test";

type Size = { width: number; height: number; edges?: boolean };

/**
 * A screen is loaded once per form and then looked at in each size of it, by changing the window.
 * Twice and not once, because some code asks for the width of the window only when it starts.
 */
export const forms: { name: string; tag: string[]; sizes: [Size, ...Size[]] }[] = [
  {
    name: "desktop",
    tag: [],
    sizes: [
      { width: 1440, height: 900, edges: true },
      { width: 1920, height: 960 },
      { width: 1024, height: 700, edges: true },
    ],
  },
  {
    name: "phone",
    tag: ["@layout"],
    sizes: [
      { width: 375, height: 812, edges: true },
      { width: 812, height: 375 },
    ],
  },
];

const day = 86_400_000;
const dayOf = (time: number) => Math.floor(time / day) * day;

/**
 * Makes the texts about times the same whenever a test runs. The clock of the page stands still at
 * `now`, and what the server says happened, or will, does so at nine in the morning. Each keeps its
 * distance in days, so that "3 hours ago", "yesterday" and "in 5 days" all stay in place.
 * An answer that a test makes itself comes from a route that it adds after this.
 */
export async function stopClock(page: Page, now = dayOf(Date.now()) + day / 2) {
  const later = dayOf(now) - dayOf(Date.now()) + (9 * day) / 24;
  const still = (key: string, value: unknown) =>
    typeof value === "number" && value > 1e12 && /(^|_)(at|since|from|until)$/.test(key)
      ? dayOf(value) + later
      : value;
  await page.clock.setFixedTime(now);
  await page.route("**/api/v1/**", async (route) => {
    const request = route.request();
    if (request.method() !== "GET" || request.resourceType() !== "fetch") return route.fallback();
    const response = await route.fetch();
    if (!response.headers()["content-type"]?.startsWith("application/json")) {
      return route.fulfill({ response });
    }
    await route.fulfill({
      response,
      body: JSON.stringify(JSON.parse(await response.text(), still)),
    });
  });
}

/**
 * Opens an address and says for every size where the window scrolls, a panel is off, or something
 * misses the edges that all share. A mistake in one size does not hide those in the others.
 * Screens without a content area, such as the one to sign in, have no such edges to compare.
 * A layout is the same on every database, so on PostgreSQL the screen only has to open.
 */
export async function look(
  page: Page,
  path: string,
  sizes: [Size, ...Size[]],
  ready = page.getByRole("heading", { level: 1 }).first(),
) {
  const { width, height } = sizes[0];
  await stopClock(page);
  await page.setViewportSize({ width, height });
  await page.goto(path);
  const opened = `${path} opens at ${width} x ${height} px`;
  await expect(page.getByRole("main"), opened).toHaveText(/\S/);
  await expect(ready, opened).toHaveText(/\S/);
  await loaded(page);
  if (onPostgres) return;

  for (const { width, height, edges } of sizes) {
    const size = `${width} x ${height} px`;
    await test.step(size, async () => {
      await page.setViewportSize({ width, height });
      await page.evaluate(drawn, { width, height });
      await loaded(page);
      const mistakes = async () => [
        ...(await page.evaluate(findOffFrame)),
        ...(edges ? await page.evaluate(findOffEdges) : []),
      ];
      await expect.soft.poll(mistakes, `${path} at ${size}`).toEqual([]);
    });
  }
}
