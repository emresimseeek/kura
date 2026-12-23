import { slug } from "./env";
import { expect, test } from "./test";

test("prints wiki pages and issues without chrome or scroll clipping", async ({ page, api }) => {
  const project = await api.createProject();
  const wikiPage = await api.post<{ id: string }>(`/spaces/${project.space_id}/pages`, {
    title: "Print checklist",
    body: "## Overview\n\nPrintable paragraph.\n\n| Col A | Col B |\n| --- | --- |\n| one | two |\n\n```ts\nconst answer = 42;\n```\n",
  });
  const issue = await api.createIssue(project, "Print issue title", {
    description: "Issue body for printing.",
  });
  await api.post(`/issues/${issue.id}/comments`, { body: "Comment that stays visible in print." });

  await page.goto(`/w/${slug}/p/${project.key}/wiki/${wikiPage.id}`);
  await expect(page.getByText("Printable paragraph.")).toBeVisible();

  await page.evaluate(() => document.documentElement.classList.add("dark"));
  await page.emulateMedia({ media: "print" });

  await expect(page.getByRole("navigation", { name: "Pages" })).toBeHidden();
  await expect(page.locator("header").first()).toBeHidden();
  await expect(page.getByText("Printable paragraph.")).toBeVisible();
  await expect(page.getByText("const answer = 42;")).toBeVisible();
  await expect(page.getByRole("columnheader", { name: "Col A" })).toBeVisible();

  const wikiPrint = await page.evaluate(() => {
    const area = document.querySelector<HTMLElement>('[data-slot="scroll-area"]');
    const areaStyle = area ? getComputedStyle(area) : null;
    const bodyStyle = getComputedStyle(document.body);
    return {
      overflow: areaStyle?.overflowY,
      bg: bodyStyle.backgroundColor,
      color: bodyStyle.color,
    };
  });
  expect(wikiPrint.overflow).toBe("visible");
  expect(wikiPrint.bg).toBe("rgb(255, 255, 255)");
  expect(wikiPrint.color).not.toBe("rgb(255, 255, 255)");

  await page.goto(`/w/${slug}/issue/${issue.key}`);
  await expect(page.getByText("Comment that stays visible in print.")).toBeVisible();

  await expect(page.locator("header").first()).toBeHidden();
  await expect(page.getByText("Issue body for printing.")).toBeVisible();
  await expect(page.getByText("Comment that stays visible in print.")).toBeVisible();
  await expect(page.getByRole("textbox", { name: "Write a comment..." })).toBeHidden();
});
