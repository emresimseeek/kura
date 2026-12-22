import { expect, test } from "vitest";
import type { Issue } from "@/api/types";
import { fitBars, nearestDay, weekBars, weekHeights, weekPeople, weekRows } from "./calendar-model";

const week = [21, 22, 23, 24, 25, 26, 27].map((day) => `2026-12-${day}`);

const issue = (number: number, start_date: string, due_date = start_date, done = false) =>
  ({
    id: String(number),
    number,
    start_date,
    due_date,
    resolved_at: done ? 1 : null,
  }) as Issue;

test("puts long issues first and finished ones last", () => {
  const bars = weekBars(
    [
      issue(1, "2026-12-22", "2026-12-22", true),
      issue(2, "2026-12-22"),
      issue(3, "2026-12-18", "2026-12-23"),
      issue(4, "2026-12-26", "2027-01-02"),
    ],
    week,
  );
  expect(bars.map(({ issue, lane, from, to }) => [issue.number, lane, from, to])).toEqual([
    [3, 0, 0, 2],
    [2, 1, 1, 1],
    [1, 2, 1, 1],
    [4, 0, 5, 6],
  ]);
  expect(bars[0]).toMatchObject({ before: true, after: false });
  expect(bars[3]).toMatchObject({ before: false, after: true });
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

test("gives people rows of their own only when several have work", () => {
  const of = (number: number, assignee_id: string | null, day = "2026-12-22") => ({
    ...issue(number, day),
    assignee_id,
  });
  const names = (id: string) => ({ a: "Ada", b: "Bo", c: "Cem" })[id] ?? "";
  // One person with something that nobody has yet is no reason for names.
  expect(weekPeople([of(1, "a"), of(2, "a"), of(3, null)], week, names)).toBeNull();
  // Neither is somebody whose work lies in another week.
  expect(weekPeople([of(1, "a"), of(2, "b", "2027-01-12")], week, names)).toBeNull();
  const rows = weekPeople(
    [of(1, null), of(2, "c"), of(3, "b"), of(4, "a"), of(5, "a")],
    week,
    names,
  );
  expect(rows?.map(({ id, bars }) => [id, bars.length])).toEqual([
    ["a", 2],
    ["b", 1],
    ["c", 1],
    [null, 1],
  ]);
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

test("finds the closest day with an issue, later ones first", () => {
  const issues = [issue(1, "2026-11-02", "2026-11-05"), issue(2, "2027-02-01")];
  expect(nearestDay(issues, "2026-12-01", "2026-12-31")).toBe("2027-02-01");
  expect(nearestDay(issues.slice(0, 1), "2026-12-01", "2026-12-31")).toBe("2026-11-05");
  expect(nearestDay([], "2026-12-01", "2026-12-31")).toBeNull();
});
