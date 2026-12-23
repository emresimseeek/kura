import { expect, test } from "vitest";
import type { Issue } from "@/api/types";
import { fitBars, nearestDay, weekBars, weekHeights, weekRows } from "./calendar-model";

const week = [21, 22, 23, 24, 25, 26, 27].map((day) => `2026-12-${day}`);

const issue = (number: number, start_date: string, due_date = start_date) =>
  ({ id: String(number), number, start_date, due_date }) as Issue;

test("puts early and long issues first", () => {
  const bars = weekBars(
    [
      issue(2, "2026-12-22"),
      issue(1, "2026-12-22"),
      issue(3, "2026-12-18", "2026-12-23"),
      issue(4, "2026-12-26", "2027-01-02"),
    ],
    week,
  );
  expect(bars.map(({ issue, lane, from, to }) => [issue.number, lane, from, to])).toEqual([
    [3, 0, 0, 2],
    [1, 1, 1, 1],
    [2, 2, 1, 1],
    [4, 0, 5, 6],
  ]);
  expect(bars[0]).toMatchObject({ before: true, after: false });
  expect(bars[3]).toMatchObject({ before: false, after: true });
});

test("puts what waits and what runs before the rest of the same days", () => {
  const bars = weekBars(
    [
      issue(1, "2026-12-23"),
      { ...issue(2, "2026-12-23"), run_started_at: 1 },
      { ...issue(3, "2026-12-23"), waits_for: "question" } as Issue,
      { ...issue(4, "2026-12-23"), waits_for: "approval", waits_for_you: true } as Issue,
      issue(5, "2026-12-23", "2026-12-24"),
    ],
    week,
  );
  expect(bars.map(({ issue }) => issue.number)).toEqual([5, 4, 3, 2, 1]);
});

test("counts what does not fit on a day", () => {
  const issues = [1, 2, 3, 4].map((number) => issue(number, "2026-12-22"));
  const all = fitBars(weekBars(issues, week), 7, 4);
  expect(all.shown).toHaveLength(4);
  expect(all.hidden).toEqual([0, 0, 0, 0, 0, 0, 0]);
  // The last row holds the number, so it hides one more.
  const some = fitBars(weekBars(issues, week), 7, 3);
  expect(some.shown.map(({ issue }) => issue.number)).toEqual([1, 2]);
  expect(some.hidden).toEqual([0, 2, 0, 0, 0, 0, 0]);
  const top = fitBars(weekBars(issues, week, "4"), 7, 3);
  expect(top.shown.map(({ issue }) => issue.number)).toEqual([4, 1]);
});

test("shares the height of a month by what is in its weeks", () => {
  // Everything fits, so all weeks are the same.
  expect(weekHeights([60, 60, 60, 60], 400, 80)).toEqual([100, 100, 100, 100]);
  // A full week takes what the others can spare, and the sum stays.
  const heights = weekHeights([180, 60, 60, 60], 400, 80);
  expect(heights[0]).toBeGreaterThan(150);
  expect(Math.min(...heights)).toBeGreaterThanOrEqual(80);
  expect(heights.reduce((all, height) => all + height, 0)).toBeCloseTo(400);
  // Rows that are left over go to the weeks that hide some.
  expect(weekRows([1, 6, 2, 0], 4 * 30 + 9 * 20, 30, 20)).toEqual([1, 5, 2, 1]);
});

test("finds the closest day with work, later ones first", () => {
  const spans: [string, string][] = [
    ["2026-11-02", "2026-11-05"],
    ["2027-02-01", "2027-02-01"],
  ];
  expect(nearestDay(spans, "2026-12-01", "2026-12-31")).toBe("2027-02-01");
  expect(nearestDay(spans.slice(0, 1), "2026-12-01", "2026-12-31")).toBe("2026-11-05");
  expect(nearestDay([], "2026-12-01", "2026-12-31")).toBeNull();
});
