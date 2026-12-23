import { slug } from "./env";
import { expect, test } from "./test";

test("prints wiki pages and issues without chrome or scroll clipping", async ({ page, api }) => {
  const project = await api.createProject();
  const longCode =
    'func main() { fmt.Println("a long line that goes on and on, further than the paper is wide, so that it has to wrap somewhere near here") }';
  const body = `## Overview\n\nPrintable paragraph.\n\n| Col A | Col B |\n| --- | --- |\n| one | two |\n\n\`\`\`go\n${longCode}\n\`\`\`\n`;
  const wikiPage = await api.post<{ id: string }>(`/spaces/${project.space_id}/pages`, {
    title: "Print checklist",
    body,
  });
  const issue = await api.createIssue(project, "Print issue title", { description: body });
  await api.post(`/issues/${issue.id}/comments`, { body: "Comment that stays visible in print." });

  await page.goto(`/w/${slug}/p/${project.key}/wiki/${wikiPage.id}`);
  await expect(page.getByText("Printable paragraph.")).toBeVisible();
  // Before the editor is loaded, the page shows a table that has its head already.
  await expect(page.locator(".ProseMirror table")).toBeVisible();

  await page.evaluate(() => document.documentElement.classList.add("dark"));
  await page.emulateMedia({ media: "print" });

  await expect(page.getByRole("navigation", { name: "Pages" })).toBeHidden();
  await expect(page.locator("header").first()).toBeHidden();
  await expect(page.getByText("Printable paragraph.")).toBeVisible();
  await expect(page.getByRole("columnheader", { name: "Col A" })).toBeVisible();
  await expect(page.getByRole("button", { name: "Add label" })).toBeHidden();
  await expect(page.getByText("No comments yet.")).toBeHidden();
  await expect(page.getByRole("heading", { name: "Comments" })).toBeHidden();

  const wikiPrint = await page.evaluate(() => {
    const area = document.querySelector<HTMLElement>('[data-slot="scroll-area"]');
    const pre = document.querySelector<HTMLElement>(".rich-text pre");
    const areaStyle = area ? getComputedStyle(area) : null;
    const preStyle = pre ? getComputedStyle(pre) : null;
    const bodyStyle = getComputedStyle(document.body);
    return {
      overflow: areaStyle?.overflowY,
      bg: bodyStyle.backgroundColor,
      color: bodyStyle.color,
      preWrap: preStyle?.whiteSpace,
      preFits: pre ? pre.scrollWidth <= pre.clientWidth + 1 : false,
      hasPrintThead: Boolean(document.querySelector("table[data-print-table] > thead")),
    };
  });
  expect(wikiPrint.overflow).toBe("visible");
  expect(wikiPrint.bg).toBe("rgb(255, 255, 255)");
  expect(wikiPrint.color).not.toBe("rgb(255, 255, 255)");
  expect(wikiPrint.preWrap).toBe("pre-wrap");
  expect(wikiPrint.preFits).toBe(true);
  expect(wikiPrint.hasPrintThead).toBe(true);

  await page.emulateMedia({ media: "screen" });
  expect(
    await page.evaluate(() => document.querySelectorAll("table[data-print-table]").length),
  ).toBe(0);
  await page.emulateMedia({ media: "print" });

  await page.goto(`/w/${slug}/issue/${issue.key}`);
  await expect(page.getByText("Comment that stays visible in print.")).toBeVisible();

  await expect(page.locator("header").first()).toBeHidden();
  await expect(page.getByText("Printable paragraph.")).toBeVisible();
  await expect(page.getByText("Comment that stays visible in print.")).toBeVisible();
  await expect(page.getByRole("textbox", { name: "Write a comment..." })).toBeHidden();
  for (const label of [
    "Add sub-issue",
    "Add link",
    "Add file",
    "Add time",
    "Start timer",
    "Write handover note",
  ]) {
    await expect(page.getByRole("button", { name: label })).toBeHidden();
  }

  const issuePrint = await page.evaluate(() => {
    const title = document.querySelector<HTMLElement>("h1");
    const facts = document.querySelector<HTMLElement>("[data-print-facts]");
    const pre = document.querySelector<HTMLElement>(".rich-text pre");
    const titleRect = title?.getBoundingClientRect();
    const factsRect = facts?.getBoundingClientRect();
    return {
      factsVisible: Boolean(facts && factsRect && factsRect.width > 0 && factsRect.height > 0),
      factsBelowTitle: Boolean(titleRect && factsRect && factsRect.top >= titleRect.bottom - 1),
      factsInPage: Boolean(
        factsRect && factsRect.right <= document.documentElement.clientWidth + 1,
      ),
      preWrap: pre ? getComputedStyle(pre).whiteSpace : null,
      preFits: pre ? pre.scrollWidth <= pre.clientWidth + 1 : false,
    };
  });
  expect(issuePrint.factsVisible).toBe(true);
  expect(issuePrint.factsBelowTitle).toBe(true);
  expect(issuePrint.factsInPage).toBe(true);
  expect(issuePrint.preWrap).toBe("pre-wrap");
  expect(issuePrint.preFits).toBe(true);
});
