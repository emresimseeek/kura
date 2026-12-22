import { findOffEdges } from "./edges";
import { slug } from "./env";
import { forms, look } from "./look";
import { expect, loaded, test } from "./test";

// What does not depend on the database has the tag @layout and runs on SQLite only.

test("the facts of an issue stay while its text scrolls", { tag: "@layout" }, async ({
  page,
  api,
}) => {
  await page.setViewportSize({ width: 1440, height: 900 });
  const project = await api.createProject();
  const description = "A line about cups.\n\n".repeat(60);
  const issue = await api.createIssue(project, "Order cups", { description });
  await page.goto(`/w/${slug}/issue/${issue.key}`);
  const fact = page.getByRole("button", { name: /^Status:/ });
  const title = page.getByRole("textbox", { name: "Title" });
  await expect(title).toBeInViewport();
  const text = page.getByRole("textbox", { name: "Add a description…" });
  await text.getByText("A line about cups.").first().hover();
  await page.mouse.wheel(0, 1000);
  await expect(title).not.toBeInViewport();
  await expect(fact).toBeInViewport();
});

for (const { name, sizes } of forms) {
  test(`an open wiki page shares its edges, ${name}`, { tag: "@layout" }, async ({ page, api }) => {
    const project = await api.createProject();
    const issue = await api.createIssue(project, "Order cups");
    const create = (title: string, fields: object) =>
      api.post<{ id: string }>(`/spaces/${project.space_id}/pages`, { title, ...fields });
    const guide = await create("Guide", {});
    const body = `## Plan\n\nSee ${issue.key} and [the guide](/p/${guide.id}).\n\n### Details\n`;
    const open = await create("Launch", { parent_id: guide.id, body, state: "draft" });
    const links = page.getByRole("region", { name: "Linked issues" });
    await look(page, `/w/${slug}/p/${project.key}/wiki/${open.id}`, sizes, links);
  });
}

for (const width of [1440, 375]) {
  test(`long names keep to their place, ${width} px wide`, { tag: "@layout" }, async ({
    page,
    api,
  }) => {
    await page.setViewportSize({ width, height: 900 });
    const name = "Vatandaş İletişim Merkezi ve Çağrı Yönetim Sisteminin Yenilenmesi";
    const project = await api.createProject({ name, sprints_enabled: true });
    const sprint = await api.post<{ id: string }>(`/projects/${project.id}/sprints`, {
      name: `Sprint ${name}`,
    });
    const dates = { start_date: "2026-12-14", end_date: "2026-12-27" };
    await api.post(`/sprints/${sprint.id}/start`, dates);
    await page.goto(`/w/${slug}/p/${project.key}/reports`);
    await expect(page.getByRole("heading", { name: "Burndown" })).toBeVisible();
    await loaded(page);
    const overflow = () =>
      page.evaluate(() => document.documentElement.scrollWidth - window.innerWidth);
    await expect.poll(overflow, "the page scrolls sideways").toBeLessThanOrEqual(1);
    await expect.poll(() => page.evaluate(findOffEdges)).toEqual([]);

    if (width < 768) await page.getByRole("button", { name: "Open sidebar" }).click();
    const pages = { name: `Show the pages of ${name}`, expanded: true };
    const nav = page.getByRole("navigation", { name: "Main navigation" });
    // Both at once, because the sidebar of a phone slides in.
    const past = () =>
      nav.getByRole("button", pages).evaluate((fold) => {
        const side = fold.closest("nav")?.getBoundingClientRect().right ?? 0;
        return fold.getBoundingClientRect().right - side;
      });
    await expect.poll(past).toBeLessThanOrEqual(0);
  });
}
