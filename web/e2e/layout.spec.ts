import { drawn, findOffEdges } from "./edges";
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

/** Where the parts of a page with one table stand, in whole pixels. */
function tablePlaces() {
  const rect = (element?: Element | null) => {
    const { left = 0, right = 0, bottom = 0, width = 0 } = element?.getBoundingClientRect() ?? {};
    return {
      left: Math.round(left),
      right: Math.round(right),
      bottom: Math.round(bottom),
      width: Math.round(width),
    };
  };
  const table = document.querySelector(".rich-text table");
  const area = table?.closest("[data-slot=scroll-area]");
  const outline = [...document.querySelectorAll("section")].find(
    (section) => section.querySelector("h2")?.textContent === "On this page",
  );
  return {
    area: rect(area),
    text: rect(document.querySelector(".rich-text > p")),
    table: rect(table),
    box: rect(table?.parentElement),
    first: rect(table?.querySelector("td")),
    sentence: rect(table?.querySelector("td:nth-child(2)")),
    state: rect(table?.querySelector("td:nth-child(4)")),
    bar: rect(table?.parentElement?.nextElementSibling),
    outline: rect(outline),
  };
}

test("a wide table takes the free room beside the text of a page", { tag: "@layout" }, async ({
  page,
  api,
}) => {
  const project = await api.createProject();
  const sentence = "Contains, on name, email and phone, whatever comes first in the row";
  const row = `| Quick search | ${sentence} | ${sentence} | half_done | Yes |\n`;
  const head = "| Function | Before | After | State | Decided |\n| --- | --- | --- | --- | --- |\n";
  const text = `## Search\n\n${"Some words. ".repeat(20)}\n\n`;
  const create = (title: string, body: string) =>
    api.post<{ id: string }>(`/spaces/${project.space_id}/pages`, { title, body });
  const plain = await create("Plain", `${text}| Name | Count |\n| --- | --- |\n| Tea | 3 |\n`);
  const wide = await create("Wide", text + head + row.repeat(40));
  const show = async (id: string, width: number) => {
    const size = { width, height: 900 };
    await page.setViewportSize(size);
    await page.goto(`/w/${slug}/p/${project.key}/wiki/${id}`);
    await expect(page.locator(".table-box:is([data-fits], [data-scrolls])")).toBeVisible();
    await loaded(page);
    await page.evaluate(drawn, size);
    return page.evaluate(tablePlaces);
  };

  const before = await show(plain.id, 1920);
  const check = async () => {
    const { area, text, table, box, state, sentence, outline } = await show(wide.id, 1920);
    const { left, right } = before.text;
    expect(text, "the text keeps its place").toMatchObject({ left, right });
    expect(table.left).toBe(text.left);
    expect(table.right, "nothing is cut off").toBe(box.right);
    expect(table.right).toBeGreaterThan(text.right);
    expect(outline.right, "the outline makes room").toBe(area.right - 32);
    expect(outline.left - table.right).toBeGreaterThanOrEqual(32);
    expect(sentence.width).toBeGreaterThan(200);
    expect(state.width).toBeLessThan(100);

    const small = await show(wide.id, 1024);
    expect(small.box).toMatchObject({ left: small.text.left, right: small.text.right });
    expect(small.table.right).toBeGreaterThan(small.box.right);
    expect(small.bar.bottom, "its scroll bar is in view").toBe(small.area.bottom);
    await page.locator(".tableWrapper").evaluate((box) => box.scrollTo({ left: 100 }));
    await expect.poll(() => page.locator(".table-bar").evaluate((bar) => bar.scrollLeft)).toBe(100);
    const moved = await page.evaluate(tablePlaces);
    expect(moved.table.left).toBe(small.table.left - 100);
    expect(moved.first.left, "the first column stays").toBe(small.first.left);
  };
  await test.step("while editing", check);
  await api.send("DELETE", `/pages/${wide.id}`);
  await test.step("while reading", check);
});

test("the cursor in a table that scrolls stays in view", { tag: "@layout" }, async ({
  page,
  api,
}) => {
  const project = await api.createProject();
  const line = (cell: string) => `|${` ${cell} |`.repeat(12)}\n`;
  const table = line("Month") + line("---") + line("1024").repeat(40);
  const { id } = await api.post<{ id: string }>(`/spaces/${project.space_id}/pages`, {
    title: "Months",
    body: `${table}\n${"Some words.\n\n".repeat(30)}`,
  });
  await page.setViewportSize({ width: 1024, height: 700 });
  await page.goto(`/w/${slug}/p/${project.key}/wiki/${id}`);
  await loaded(page);
  await expect(page.locator(".table-box[data-scrolls]")).toBeVisible();
  const rows = page.locator(".table-box tr");
  // The first cell of a new row stays in place at the side, and still has to be scrolled to.
  await rows.last().locator("td").last().click();
  await page.locator(".table-box").evaluate((box) => {
    const area = box.closest("[data-slot=scroll-area]");
    if (area)
      area.scrollTop += box.getBoundingClientRect().bottom - area.getBoundingClientRect().bottom;
  });
  await page.keyboard.press("Tab");
  await expect(rows).toHaveCount(42);
  await expect(rows.last().locator("td").first()).toBeInViewport({ ratio: 1 });
  await page.keyboard.type("New");
  const bar = page.locator(".table-bar");
  const reached = () =>
    bar.evaluate((bar) => {
      const { left, top, height } = bar.getBoundingClientRect();
      return document.elementFromPoint(left + 20, top + height / 2) === bar;
    });
  expect(await reached(), "nothing covers the scroll bar").toBe(true);
});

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

test("one button for a new issue, wherever the sidebar is", { tag: "@layout" }, async ({
  page,
  api,
}) => {
  await page.setViewportSize({ width: 1440, height: 900 });
  const project = await api.createProject();
  await page.goto(`/w/${slug}/p/${project.key}/board`);
  await expect(page.getByRole("heading", { level: 1, name: "Board" })).toBeVisible();
  await loaded(page);
  const button = page.getByRole("button", { name: "New issue", exact: true });
  const bar = page.getByRole("banner");
  await expect(button).toHaveCount(1);
  await expect(bar.getByRole("button", { name: "New issue", exact: true })).toHaveCount(0);

  await page.getByRole("button", { name: "Close sidebar" }).click();
  await expect(page.getByRole("button", { name: "Open sidebar" })).toBeVisible();
  await expect(button).toHaveCount(1);
  await button.click();
  await expect(page.getByRole("dialog", { name: "New issue" })).toBeVisible();
  await page.keyboard.press("Escape");

  // The sidebar of a phone lies over the bar, whether the one of the desktop is open or not.
  await page.getByRole("button", { name: "Open sidebar" }).click();
  await page.setViewportSize({ width: 375, height: 812 });
  await expect(button).toHaveCount(1);
  await page.getByRole("button", { name: "Open sidebar" }).click();
  await expect(page.getByRole("dialog", { name: "Main navigation" })).toBeVisible();
  await expect(button).toHaveCount(1);
});

test("a running timer leaves the title its room on a phone", { tag: "@layout" }, async ({
  page,
  api,
}) => {
  const project = await api.createProject({ sprints_enabled: true });
  await api.post(`/projects/${project.id}/sprints`, { name: "Sprint one" });
  await api.post(`/projects/${project.id}/releases`, { name: "v1.0.0" });
  const issue = await api.createIssue(project, "Order cups");
  // A real one would run on every other screen of this account too.
  await page.route("**/api/v1/me/timer", (route) =>
    route.fulfill({
      json: {
        id: "timer",
        issue_id: issue.id,
        issue_key: issue.key,
        issue_title: "Order cups",
        started_at: Date.now() - 45_296_000,
        ended_at: null,
        seconds: 0,
        note: "",
      },
    }),
  );
  await page.setViewportSize({ width: 375, height: 812 });
  for (const [path, title, button] of [
    [`/w/${slug}/projects`, "Projects", "New project"],
    [`/w/${slug}/p/${project.key}/sprints`, "Sprints", "Create sprint"],
    [`/w/${slug}/p/${project.key}/releases`, "Releases", "New release"],
    // Without an icon.
    [`/settings/w/${slug}/templates`, "Page templates", "New template"],
  ]) {
    await page.goto(path);
    const bar = page.getByRole("banner");
    await expect(bar.getByRole("timer")).toBeVisible();
    // Still there by its name.
    await expect(bar.getByRole("button", { name: button, exact: true })).toBeVisible();
    await loaded(page);
    const heading = bar.getByRole("heading", { level: 1, name: title });
    const hidden = () => heading.evaluate((element) => element.scrollWidth - element.clientWidth);
    await expect.poll(hidden, `${title} is cut off`).toBeLessThanOrEqual(0);
    await expect.poll(() => page.evaluate(findOffEdges)).toEqual([]);
  }
});
