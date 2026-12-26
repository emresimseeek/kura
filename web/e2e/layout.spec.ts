import type { Page } from "@playwright/test";
import { drawn, findOffEdges, findOffFrame } from "./edges";
import { slug } from "./env";
import { forms, look, stopClock } from "./look";
import { type Api, expect, loaded, signedOut, test } from "./test";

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
  const section = (title: string) =>
    [...document.querySelectorAll("section")].find(
      (section) => section.querySelector("h2")?.textContent === title,
    );
  const table = document.querySelector(".rich-text table");
  const area = table?.closest("[data-slot=scroll-area]");
  return {
    area: rect(area),
    title: rect(area?.querySelector("h1")?.parentElement),
    text: rect(document.querySelector(".rich-text > p")),
    table: rect(table),
    box: rect(table?.parentElement),
    first: rect(table?.querySelector("td")),
    sentence: rect(table?.querySelector("td:nth-child(2)")),
    state: rect(table?.querySelector("td:nth-child(4)")),
    bar: rect(table?.parentElement?.nextElementSibling),
    code: rect(document.querySelector(".rich-text > .code-block")),
    comments: rect(section("Comments")),
    outline: rect(section("On this page")),
  };
}

const sentence = "Contains, on name, email and phone, whatever comes first in the row";
const wideRow = `| Quick search | ${sentence} | ${sentence} | half_done | Yes |\n`;
const wideHead =
  "| Function | Before | After | State | Decided |\n| --- | --- | --- | --- | --- |\n";
const smallTable = "| Name | Count |\n| --- | --- |\n| Tea | 3 |\n";
const someWords = `${"Some words. ".repeat(20)}\n\n`;

/** Makes pages with one table each and measures them in a window of a certain width. */
async function pagesWithTables(page: Page, api: Api) {
  const project = await api.createProject();
  return {
    create: (title: string, body: string) =>
      api.post<{ id: string }>(`/spaces/${project.space_id}/pages`, { title, body }),
    show: async (id: string, width: number) => {
      const size = { width, height: 900 };
      await page.setViewportSize(size);
      await page.goto(`/w/${slug}/p/${project.key}/wiki/${id}`);
      await expect(page.locator(".table-box:is([data-fits], [data-scrolls])")).toBeVisible();
      await loaded(page);
      await page.evaluate(drawn, size);
      return page.evaluate(tablePlaces);
    },
  };
}

/** A page fills its area up to the gutter, which is the same at both sides, but for rounding. */
function expectToFill({ area }: ReturnType<typeof tablePlaces>, left: number, right: number) {
  const [before, after] = [left - area.left, area.right - right];
  expect(Math.abs(before - after), `${before} px left, ${after} px right`).toBeLessThanOrEqual(1);
  expect(Math.abs(before - 32), "the usual gutter").toBeLessThanOrEqual(1);
}

test("a page is as wide as its area, whatever is in it", { tag: "@layout" }, async ({
  page,
  api,
}) => {
  const { create, show } = await pagesWithTables(page, api);
  const code = "```sh\nbrew tea\n```\n\n";
  const small = await create("Small", someWords + smallTable);
  const wide = await create("Wide", someWords + code + wideHead + wideRow.repeat(13));
  const check = async () => {
    for (const width of [1440, 2560]) {
      const usual = await show(small.id, width);
      const { area, title, text, table, box, comments, code, sentence, state } = await show(
        wide.id,
        width,
      );
      await test.step(`${width} px wide`, () => {
        expectToFill(usual, usual.text.left, usual.text.right);
        expect(usual.table.left).toBe(usual.text.left);
        for (const { left, right } of [usual.title, usual.comments]) {
          expect({ left, right }).toEqual({ left: usual.text.left, right: usual.text.right });
        }

        expect(table.right, "nothing is cut off").toBe(box.right);
        expect(table.left).toBe(text.left);
        expect(table.right).toBeLessThanOrEqual(text.right);
        expectToFill({ ...usual, area }, text.left, text.right);
        for (const { left, right } of [title, code, comments]) {
          expect({ left, right }).toEqual({ left: text.left, right: text.right });
        }
        expect(state.width).toBeLessThan(sentence.width);
      });
    }
  };
  await test.step("while editing", check);
  await api.send("DELETE", `/pages/${small.id}`);
  await api.send("DELETE", `/pages/${wide.id}`);
  await test.step("while reading", check);
});

test("a wide table and the outline of a page share its room", { tag: "@layout" }, async ({
  page,
  api,
}) => {
  const { create, show } = await pagesWithTables(page, api);
  const text = `## Search\n\n${someWords}`;
  const small = await create("Small", text + smallTable);
  const wide = await create("Wide", text + wideHead + wideRow.repeat(40));
  const usual = await show(small.id, 2560);
  expectToFill(usual, usual.text.left, usual.outline.right);
  expect(usual.outline.left - usual.text.right).toBe(32);

  const check = async () => {
    for (const width of [1500, 2560]) {
      const places = await show(wide.id, width);
      const { table, box, text, outline } = places;
      expectToFill(places, text.left, outline.right);
      expect(table.right, "nothing is cut off").toBe(box.right);
      expect(outline.left - text.right).toBe(32);
      // The outline is narrow where a table needs the room, and wider in a large window.
      if (width > 1500) expect(outline.width).toBeGreaterThan(288);
      else expect(outline.width).toBeLessThan(288);
    }

    const low = await show(wide.id, 1024);
    expect(low.box).toMatchObject({ left: low.text.left, right: low.text.right });
    expect(low.table.right).toBeGreaterThan(low.box.right);
    expect(low.bar.bottom, "its scroll bar is in view").toBe(low.area.bottom);
    await page.locator(".tableWrapper").evaluate((box) => box.scrollTo({ left: 100 }));
    await expect.poll(() => page.locator(".table-bar").evaluate((bar) => bar.scrollLeft)).toBe(100);
    const moved = await page.evaluate(tablePlaces);
    expect(moved.table.left).toBe(low.table.left - 100);
    expect(moved.first.left, "the first column stays").toBe(low.first.left);
  };
  await test.step("while editing", check);
  await api.send("DELETE", `/pages/${wide.id}`);
  await test.step("while reading", check);
});

test("a page keeps its left edge while one types in a table", { tag: "@layout" }, async ({
  page,
  api,
}) => {
  const { create, show } = await pagesWithTables(page, api);
  const row = `| ${sentence} | ${sentence} | Tea |\n`;
  const { id } = await create("Teas", `| Before | After | Name |\n| --- | --- | --- |\n${row}`);
  const before = await show(id, 2560);
  expectToFill(before, before.text.left, before.text.right);
  await page.locator(".rich-text td", { hasText: /^Tea$/ }).click();
  await page.keyboard.press("End");
  // Each letter alone, because the first one counts too.
  for (const letter of " from the hills in the north") {
    await page.keyboard.type(letter);
    expect((await page.evaluate(tablePlaces)).title.left).toBe(before.title.left);
  }
  const typed = await page.evaluate(tablePlaces);
  expect(typed.table.right).toBeGreaterThan(before.table.right);

  await page.getByRole("button", { name: "Save page" }).click();
  await expect(page.getByRole("button", { name: "Save page" })).toHaveCount(0);
  const saved = await page.evaluate(tablePlaces);
  expect(saved.table.width).toBe(typed.table.width);
  expectToFill(saved, saved.text.left, saved.text.right);
});

test("the list of pages is wider in a large window", { tag: "@layout" }, async ({ page, api }) => {
  const project = await api.createProject();
  const create = (title: string) =>
    api.post<{ id: string }>(`/spaces/${project.space_id}/pages`, { title });
  const name = "Full comparison of the cups:";
  await create(`${name} handles`);
  const { id } = await create(`${name} colors`);
  const edge = page.getByRole("separator", { name: "Width of the list of pages" });
  for (const [width, list] of [
    [1440, "288"],
    [1920, "322"],
    [2560, "368"],
  ] as const) {
    await page.setViewportSize({ width, height: 900 });
    await page.goto(`/w/${slug}/p/${project.key}/wiki/${id}`);
    await expect(edge).toHaveAttribute("aria-valuenow", list);
    // A long name goes on in a second line, so its end can be read.
    const link = page.getByRole("link", { name: `${name} colors` });
    await expect(link).toHaveAttribute("aria-current", "page");
    const cut = () =>
      link
        .locator("[data-name]")
        .evaluate(
          (name) => name.scrollHeight - name.clientHeight + name.scrollWidth - name.clientWidth,
        );
    await expect.poll(cut).toBeLessThanOrEqual(0);
  }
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
  // Until the editor is there, a copy of the text to read stands in its place.
  const shown = page.locator("[contenteditable=true] .table-box");
  await expect(shown.and(page.locator("[data-scrolls]"))).toBeVisible();
  const rows = shown.locator("tr");
  // The first cell of a new row stays in place at the side, and still has to be scrolled to.
  await rows.last().locator("td").last().click();
  await shown.evaluate((box) => {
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
    await stopClock(page);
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

/** The free room behind the title in the top bar, below 0 when the title is cut off. */
function roomBehindTitle(title: HTMLElement): number {
  const cut = title.scrollWidth - title.clientWidth;
  if (cut > 0) return -cut;
  const text = document.createRange();
  text.selectNodeContents(title);
  const place = title.closest("nav")?.parentElement;
  if (!place) throw new Error("The title does not stand in the top bar.");
  return place.getBoundingClientRect().width - text.getBoundingClientRect().width;
}

/** The buttons and links of the top bar that show neither an icon nor text, by their names. */
function findBlank(bar: HTMLElement): string[] {
  const visible = (element: Element) =>
    element.checkVisibility({ opacityProperty: true, visibilityProperty: true });
  const hasSize = ({ width, height }: DOMRect) => width >= 4 && height >= 4;
  function shows(node: Node): boolean {
    if (node instanceof Text) {
      const text = document.createRange();
      text.selectNodeContents(node);
      return hasSize(text.getBoundingClientRect());
    }
    // What only screen readers get is in a box of 1 px.
    if (!(node instanceof Element) || !visible(node) || !hasSize(node.getBoundingClientRect())) {
      return false;
    }
    return node.matches("svg, img") || [...node.childNodes].some(shows);
  }
  return [...bar.querySelectorAll("button, a")]
    .filter((element) => visible(element) && !shows(element))
    .map((element) => element.getAttribute("aria-label") ?? element.textContent ?? "");
}

/** How wide the time of a timer would be with each digit alone, such as 77:77:77. */
function widthsOfDigits(time: HTMLElement): number[] {
  return Array.from("0123456789", (digit) => {
    const copy = time.cloneNode() as HTMLElement;
    copy.textContent = `${digit}${digit}:${digit}${digit}:${digit}${digit}`;
    time.after(copy);
    const { width } = copy.getBoundingClientRect();
    copy.remove();
    return width;
  });
}

const hour = 3_600_000;
/** The clock of the page stands still, so that the timer always shows the same. */
const now = Date.UTC(2026, 11, 23, 12);

/** Opens a page in a language beside a timer. Both are only there, others use this account too. */
async function besideTimer(page: Page, issue: { id: string; key: string }, locale = "en") {
  await stopClock(page, now);
  await page.route("**/api/v1/me/timer", (route) =>
    route.fulfill({
      json: {
        id: "timer",
        issue_id: issue.id,
        issue_key: issue.key,
        issue_title: "Order cups",
        // It says 99:59:59, which takes the most room, see "no time on a timer".
        started_at: now - 100 * hour + 1000,
        ended_at: null,
        seconds: 0,
        note: "",
      },
    }),
  );
  await page.route("**/api/v1/me", async (route) => {
    const response = await route.fetch();
    await route.fulfill({ response, json: { ...(await response.json()), locale } });
  });
}

/** A workspace with an account of GitHub, so that its projects can connect a repository. */
const withAccount = (page: Page) =>
  page.route("**/api/v1/workspaces/*/git-accounts", (route) =>
    route.fulfill({
      json: [
        {
          id: "account",
          workspace_id: "workspace",
          kind: "token",
          name: "tarnwick-goods",
          state: "ok",
          state_at: now,
          expires_at: null,
          messages: false,
          last_message_at: null,
          repo_count: 0,
          url: null,
          install_url: null,
          missing_permissions: [],
          missing_events: [],
          permissions_url: null,
          created_by: null,
          created_at: now,
        },
      ],
    }),
  );

/**
 * The screens with a button in the top bar whose title there is their h1, and what the button is called
 * in English and in Turkish. A page of the wiki is below. An issue and an API key have only icon buttons.
 */
const withButton = {
  "administration and account": [
    ["/settings/api-keys", "Create API key", "API key oluştur"],
    ["/settings/admin/users", "Create user", "Kullanıcı oluştur"],
    ["/settings/admin/system", "Refresh", "Yenile"],
    ["/settings/admin/webhooks", "Create webhook", "Webhook oluştur"],
  ],
  "settings of a workspace": [
    [`/settings/w/${slug}/members`, "Invite person", "Kişi davet et"],
    [`/settings/w/${slug}/agents`, "New agent", "Yeni agent"],
    [`/settings/w/${slug}/labels`, "Create label", "Label oluştur"],
    [`/settings/w/${slug}/standards`, "New standard", "Yeni standart"],
    [`/settings/w/${slug}/templates`, "New template", "Yeni şablon"],
    [`/settings/w/${slug}/github`, "Connect GitHub", "GitHub bağla"],
  ],
  "projects and inbox": [
    [`/settings/w/${slug}/p/KEY/fields`, "Add field", "Alan ekle"],
    [`/settings/w/${slug}/p/KEY/releases`, "Open releases", "Release'leri aç"],
    [`/settings/w/${slug}/p/KEY/code`, "Connect repository", "Repository bağla"],
    [`/w/${slug}/inbox`, "Actions for the inbox", "Gelen kutusu işlemleri"],
    [`/w/${slug}/projects`, "New project", "Yeni proje"],
    [`/w/${slug}/p/KEY/sprints`, "Create sprint", "Sprint oluştur"],
    [`/w/${slug}/p/KEY/releases`, "New release", "Yeni release"],
  ],
} as const;

for (const [area, screens] of Object.entries(withButton)) {
  for (const locale of ["en", "tr"] as const) {
    const name = `a running timer leaves the title its room on a phone, ${area}, ${locale}`;
    test(name, { tag: "@layout" }, async ({ page, api }) => {
      const project = await api.createProject({ sprints_enabled: true });
      await api.post(`/projects/${project.id}/sprints`, { name: "Sprint one" });
      await api.post(`/projects/${project.id}/releases`, { name: "v1.0.0" });
      await besideTimer(page, await api.createIssue(project, "Order cups"), locale);
      await withAccount(page);
      const bar = page.getByRole("banner");
      const heading = bar.getByRole("heading", { level: 1 });
      for (const [address, en, tr] of screens) {
        await page.setViewportSize({ width: 375, height: 812 });
        await page.goto(address.replace("KEY", project.key));
        await expect(page.locator("html")).toHaveAttribute("lang", locale);
        await expect(bar.getByRole("timer")).toHaveText("99:59:59");
        // Still there by its name.
        const label = { name: { en, tr }[locale], exact: true };
        await expect(bar.getByRole("button", label).or(bar.getByRole("link", label))).toBeVisible();
        await expect(heading).not.toBeEmpty();
        await loaded(page);
        await page.evaluate(() => document.fonts.ready.then(() => undefined));
        for (const width of [375, 360]) {
          await page.setViewportSize({ width, height: 812 });
          // As much as between the parts of the bar. Letters are not as wide on every system.
          await expect
            .poll(() => heading.evaluate(roomBehindTitle), `${address} at ${width}`)
            .toBeGreaterThanOrEqual(8);
          expect(await bar.evaluate(findBlank), `${address} at ${width}`).toEqual([]);
          await expect.poll(() => page.evaluate(findOffEdges), address).toEqual([]);
        }
      }
    });
  }
}

for (const [locale, name] of [
  ["en", "Publish"],
  ["tr", "Yayımla"],
] as const) {
  test(`a draft page beside a running timer on a phone, ${locale}`, { tag: "@layout" }, async ({
    page,
    api,
  }) => {
    const project = await api.createProject();
    const draft = await api.post<{ id: string }>(`/spaces/${project.space_id}/pages`, {
      title: "How cups are ordered",
      state: "draft",
    });
    await besideTimer(page, await api.createIssue(project, "Order cups"), locale);
    // The server answers the button when the test says so.
    let answer = () => {};
    const answered = new Promise<void>((resolve) => {
      answer = resolve;
    });
    await page.route(`**/api/v1/pages/${draft.id}`, async (route) => {
      if (route.request().method() === "PATCH") await answered;
      await route.fallback();
    });
    await page.setViewportSize({ width: 375, height: 812 });
    await page.goto(`/w/${slug}/p/${project.key}/wiki/${draft.id}`);
    await expect(page.locator("html")).toHaveAttribute("lang", locale);
    const bar = page.getByRole("banner");
    await expect(bar.getByRole("timer")).toHaveText("99:59:59");
    const publish = bar.getByRole("button", { name, exact: true });
    await expect(publish).toBeVisible();
    await loaded(page);
    await expect(page.getByText({ en: "3 hours ago", tr: "3 saat önce" }[locale])).toBeVisible();
    await page.evaluate(() => document.fonts.ready.then(() => undefined));
    const title = bar.getByRole("listitem").filter({ hasText: "How cups are ordered" });
    // The title may be cut, because it stands right below as the heading, but its start shows.
    const check = async (width: number) => {
      const size = { width, height: 812 };
      await page.setViewportSize(size);
      await page.evaluate(drawn, size);
      expect(await bar.evaluate(findBlank), `at ${width}`).toEqual([]);
      const start = await title.evaluate((title) => title.clientWidth);
      expect(start, `the title at ${width}`).toBeGreaterThanOrEqual(16);
      const past = await bar.evaluate((bar) => bar.scrollWidth - bar.clientWidth);
      expect(past, `past the edge at ${width}`).toBeLessThanOrEqual(0);
      const off = async () => [
        ...(await page.evaluate(findOffFrame)),
        ...(await page.evaluate(findOffEdges)),
      ];
      await expect.poll(off, `at ${width}`).toEqual([]);
    };
    for (const width of [375, 360]) await check(width);

    const place = await publish.boundingBox();
    await publish.click();
    await expect(publish).toBeDisabled();
    await check(360);
    expect(await publish.boundingBox(), "it stays in place while it waits").toEqual(place);
    answer();
    await expect(publish).toHaveCount(0);
  });
}

test("no time on a timer takes more room on a phone than 99:59:59", { tag: "@layout" }, async ({
  page,
  api,
}) => {
  await besideTimer(page, await api.createIssue(await api.createProject(), "Order cups"));
  await page.setViewportSize({ width: 360, height: 812 });
  await page.goto(`/w/${slug}/projects`);
  const time = page.getByRole("banner").getByRole("timer");
  await expect(time).toHaveText("99:59:59");
  await loaded(page);
  await page.evaluate(() => document.fonts.ready.then(() => undefined));
  const width = () => time.evaluate((element) => element.getBoundingClientRect().width);
  const widest = await width();
  // Whatever its digits are, because all are equally wide.
  expect(new Set(await time.evaluate(widthsOfDigits)).size).toBe(1);
  // Longer times have no seconds there.
  for (const hours of [100, 1000]) {
    await page.clock.setFixedTime(now + (hours - 100) * hour + 1000);
    await expect(time).toHaveText(`${hours}:00:00`);
    expect(await width()).toBeLessThanOrEqual(widest);
  }
});

test("the text of a checkbox may end anywhere, one that is pushed to the right not", {
  tag: "@layout",
}, async ({ page }) => {
  await page.setViewportSize({ width: 375, height: 812 });
  /** What is said of a box of 16 px and a text behind it that ends 10 px before the edge. */
  const problems = async (gap: number) => {
    await page.setContent(`
      <main id="content" class="content-area" style="position: fixed; inset: 0">
        <div style="display: flex; gap: ${gap}px; margin: 0 26px 0 16px">
          <i style="flex: none; box-sizing: border-box; width: 16px; height: 16px; border: 1px solid"></i>
          <span style="flex: 1; overflow: hidden; white-space: nowrap">${"text ".repeat(40)}</span>
        </div>
      </main>`);
    return page.evaluate(findOffEdges);
  };
  expect(await problems(8)).toEqual([]);
  expect(await problems(9)).toEqual([expect.stringMatching(/^right -10\.0: text/)]);
});

test("a label behind a text may end anywhere, one that is pushed to the right not", {
  tag: "@layout",
}, async ({ page }) => {
  await page.setViewportSize({ width: 375, height: 812 });
  /** What is said of a text and a label behind it that ends 10 px before the edge. */
  const problems = async (gap: number) => {
    await page.setContent(`
      <main id="content" class="content-area" style="position: fixed; inset: 0">
        <div style="display: flex; gap: ${gap}px; margin: 0 26px 0 16px">
          <span style="flex: 1; overflow: hidden; white-space: nowrap">${"text ".repeat(40)}</span>
          <b data-slot="badge" style="flex: none; border: 1px solid gray; border-radius: 4px">Draft</b>
        </div>
      </main>`);
    return page.evaluate(findOffEdges);
  };
  expect(await problems(16)).toEqual([]);
  expect(await problems(25)).toEqual([expect.stringMatching(/^right -10\.0: Draft/)]);
});

/** As long as the server allows. */
const longProvider = "Tarnwick Goods Company Account for Staff";

/** A server with an own way to sign in, with this name. */
const withProvider = (page: Page, oidc_name: string) =>
  page.route("**/api/v1/instance", async (route) => {
    const response = await route.fetch();
    const json = { ...(await response.json()), providers: ["oidc"], oidc_name };
    await route.fulfill({ response, json });
  });

test.describe("without a session", () => {
  test.use({ storageState: signedOut });
  test("a long name of a way to sign in keeps to the form", { tag: "@layout" }, async ({
    page,
  }) => {
    await withProvider(page, longProvider);
    const button = page.getByRole("link", { name: `Continue with ${longProvider}` });
    const sides = (element: Element) => {
      const { left, right } = element.getBoundingClientRect();
      return { left, right };
    };
    for (const width of [375, 360]) {
      await page.setViewportSize({ width, height: 812 });
      await page.goto("/sign-in");
      await expect(button).toBeVisible();
      const field = await page.getByLabel("Email").evaluate(sides);
      expect(await button.evaluate(sides), `at ${width}`).toEqual(field);
      await expect.poll(() => page.evaluate(findOffFrame), `at ${width}`).toEqual([]);
    }
  });
});

test("a long name of a way to sign in leaves room for its button", { tag: "@layout" }, async ({
  page,
}) => {
  await stopClock(page);
  await withProvider(page, longProvider);
  await page.route("**/api/v1/me", async (route) => {
    const response = await route.fetch();
    await route.fulfill({ response, json: { ...(await response.json()), providers: ["oidc"] } });
  });
  await page.setViewportSize({ width: 360, height: 812 });
  await page.goto("/settings/security");
  const unlink = page.getByRole("button", { name: `Unlink ${longProvider}` });
  await expect(unlink).toBeVisible();
  await loaded(page);
  await expect.poll(() => page.evaluate(findOffEdges)).toEqual([]);
  const width = (element: Element) => element.getBoundingClientRect().width;
  const name = page.getByText(longProvider, { exact: true });
  expect(await name.evaluate(width)).toBeGreaterThan(await unlink.evaluate(width));
});

test("the numbers of a chart keep their form wherever they stand", { tag: "@layout" }, async ({
  page,
  api,
}) => {
  const project = await api.createProject();
  await api.createIssue(project, "Order cups");
  const tokens = { input: 999_999, cache_write: 0, cache_read: 0, output: 0 };
  const week = { start: "2026-12-14", runs: 1, ...tokens };
  await page.route("**/api/v1/projects/*/usage", (route) =>
    route.fulfill({
      json: {
        runs: 12,
        weeks: Array.from({ length: 12 }, () => week),
        models: [],
        agents: [],
        epics: [],
      },
    }),
  );
  for (const width of [1440, 360]) {
    await page.setViewportSize({ width, height: 812 });
    await page.goto(`/w/${slug}/p/${project.key}/reports`);
    const chart = page.getByRole("application", { name: /By week/ });
    await expect(chart).toBeVisible();
    await loaded(page);
    await page.evaluate(() => document.fonts.ready.then(() => undefined));
    await chart.focus();
    const widths = new Set<number>();
    for (let index = 0; index < 12; index++) {
      await page.keyboard.press("ArrowRight");
      const label = index === 11 ? "This week" : "Dec 14";
      const place = await chart.evaluate((chart, label) => {
        const box = chart.nextElementSibling?.firstElementChild;
        if (!box?.textContent?.startsWith(label)) throw new Error(`No numbers of ${label}`);
        const { left, right, width, height } = box.getBoundingClientRect();
        const edge = chart.getBoundingClientRect();
        return { width, height, past: Math.max(edge.left - left, right - edge.right) };
      }, label);
      widths.add(Math.round(place.width));
      // Two lines of text, one for the week and one for the tokens.
      expect(place.height, `week ${index} at ${width}`).toBeLessThan(48);
      expect(place.past, `past the chart, week ${index} at ${width}`).toBeLessThanOrEqual(1);
    }
    expect([...widths], `at ${width}`).toHaveLength(1);
  }
});

test("a long title of a dialog ends before the button that closes it", { tag: "@layout" }, async ({
  page,
}) => {
  const name = "Vatandaş İletişim Merkezi ve Çağrı Yönetim Sisteminin Yenilenmesi";
  await page.route("**/api/v1/admin/users*", async (route) => {
    const response = await route.fetch();
    const [first] = await response.json();
    await route.fulfill({ response, json: [{ ...first, name }] });
  });
  for (const width of [1440, 360]) {
    await page.setViewportSize({ width, height: 812 });
    await page.goto("/settings/admin/users");
    await page.getByRole("button", { name: `Manage ${name}` }).click();
    const dialog = page.getByRole("dialog", { name });
    const title = await dialog.getByRole("heading", { name }).evaluate((title) => {
      return title.getBoundingClientRect().right - parseFloat(getComputedStyle(title).paddingRight);
    });
    const close = await dialog
      .getByRole("button", { name: "Close" })
      .evaluate((button) => button.getBoundingClientRect().left);
    expect(title, `at ${width}`).toBeLessThanOrEqual(close);
  }
});

test("an agent's owner shows whole with room and shrinks before the name", {
  tag: "@layout",
}, async ({ page }) => {
  const owner = "Deniz Çeliktaşoğlu";
  const longOwner = "Deniz Çeliktaşoğlu Yılmazdemir";
  const agents = [
    { id: "agent-short", name: "A", owner_name: owner },
    { id: "agent-codex", name: "Codex", owner_name: owner },
    { id: "agent-long", name: "Northbound Assistant", owner_name: longOwner },
  ];
  await page.route("**/api/v1/admin/users*", async (route) => {
    const response = await route.fetch();
    const [first] = await response.json();
    await route.fulfill({
      response,
      json: [
        first,
        ...agents.map((agent) => ({
          ...first,
          ...agent,
          email: null,
          kind: "agent",
          agent_type: "runner",
          program_of: null,
          owner_id: first.id,
          is_admin: false,
          disabled_at: null,
          avatar_file_id: null,
          last_seen_at: null,
        })),
      ],
    });
  });

  for (const [width, height] of [
    [2000, 1000],
    [1280, 800],
    [375, 812],
  ] as const) {
    await page.setViewportSize({ width, height });
    await page.goto("/settings/admin/users");
    await expect(
      page.getByRole("button", { name: `Manage Northbound Assistant · ${longOwner}` }),
    ).toBeVisible();
    await loaded(page);
    await page.evaluate(() => document.fonts.ready.then(() => undefined));
    await page.evaluate(drawn, { width, height });

    for (const agent of agents) {
      const full = `${agent.name} · ${agent.owner_name}`;
      const parts = await page
        .locator("main ul > li", { has: page.getByRole("button", { name: `Manage ${full}` }) })
        .locator(`[title="${full}"]`)
        .evaluate((el) => {
          const [name, , owner] = el.children;
          if (!name || !owner) throw new Error("Missing name or owner span");
          const box = el.getBoundingClientRect();
          const nameRect = name.getBoundingClientRect();
          const ownerRect = owner.getBoundingClientRect();
          return {
            height: box.height,
            nameScroll: name.scrollWidth,
            nameClient: name.clientWidth,
            nameHeight: nameRect.height,
            nameBottom: nameRect.bottom,
            ownerScroll: owner.scrollWidth,
            ownerClient: owner.clientWidth,
            ownerHeight: ownerRect.height,
            ownerBottom: ownerRect.bottom,
          };
        });
      const label = `${agent.name} at ${width}`;
      expect(parts.nameScroll, `${label} name`).toBeLessThanOrEqual(parts.nameClient);
      if (width >= 1280) {
        expect(parts.ownerScroll, `${label} owner`).toBeLessThanOrEqual(parts.ownerClient);
      } else {
        expect(parts.height, `${label} single line`).toBeLessThanOrEqual(28);
        expect(parts.nameHeight, `${label} name line`).toBeLessThanOrEqual(24);
        expect(parts.ownerHeight, `${label} owner line`).toBeLessThanOrEqual(24);
        expect(Math.abs(parts.nameBottom - parts.ownerBottom), `${label} baseline`).toBeLessThan(3);
        if (agent.id === "agent-long") {
          expect(parts.ownerClient, `${label} owner visible`).toBeGreaterThan(0);
          expect(parts.ownerScroll, `${label} owner truncated`).toBeGreaterThan(parts.ownerClient);
        }
      }
    }

    if (width === 375) {
      const overflow = await page.evaluate(() => {
        const area = document.querySelector("[data-slot=scroll-area]");
        return {
          doc: document.documentElement.scrollWidth - document.documentElement.clientWidth,
          area: area ? area.scrollWidth - area.clientWidth : 0,
        };
      });
      expect(overflow, "no horizontal overflow at 375").toEqual({ doc: 0, area: 0 });
    }
  }
});

test("the parts of a page of settings end with what is seen of them", { tag: "@layout" }, async ({
  page,
}) => {
  await page.setViewportSize({ width: 1440, height: 900 });
  await page.goto(`/settings/w/${slug}/transfer`);
  await expect(page.getByRole("button", { name: "Import Markdown" })).toBeVisible();
  await loaded(page);
  const parts = await page.locator("#content section").evaluateAll((parts) =>
    parts.map((part) => {
      const last = [...part.querySelectorAll("button, a")].at(-1);
      const below =
        part.getBoundingClientRect().bottom - (last?.getBoundingClientRect().bottom ?? 0);
      return { name: part.querySelector("h2")?.textContent, below: Math.round(below) };
    }),
  );
  expect(parts.length).toBeGreaterThan(2);
  expect(parts.filter(({ below }) => below !== 0)).toEqual([]);
});
