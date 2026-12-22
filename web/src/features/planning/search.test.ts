import { expect, test } from "vitest";
import { periodStart } from "@/api/activity";
import { parseActivitySearch } from "./search";

test("reads what the activity page keeps in the address", () => {
  expect(parseActivitySearch({})).toEqual({});
  expect(parseActivitySearch({ view: "all", project: "p", person: "u", since: "week" })).toEqual({
    view: "all",
    project: "p",
    person: "u",
    since: "week",
  });
  expect(parseActivitySearch({ since: "1767225600000" })).toEqual({ since: 1_767_225_600_000 });
  for (const wrong of ["never", "-5", "1.5", "", null, Number.POSITIVE_INFINITY]) {
    expect(parseActivitySearch({ view: "some", since: wrong })).toEqual({});
  }
});

test("knows when a period begins", () => {
  const now = new Date(2026, 2, 3, 9, 30).getTime();
  expect(periodStart("visit", now)).toBeUndefined();
  expect(periodStart("today", now)).toBe(new Date(2026, 2, 3).getTime());
  expect(periodStart("day", now)).toBe(new Date(2026, 2, 2, 9, 30).getTime());
  expect(periodStart("week", now)).toBe(new Date(2026, 1, 24, 9, 30).getTime());
  expect(periodStart(5, now)).toBe(5);
});
