import { expect, test } from "vitest";
import { clockIn, lastDay, quickDays, whenIn } from "./remind-time";

test("offers the next Monday, and never today", () => {
  expect(quickDays("2026-12-23").monday).toBe("2026-12-28");
  expect(quickDays("2026-12-27").monday).toBe("2026-12-28");
  expect(quickDays("2026-12-28").monday).toBe("2027-01-04");
});

test("counts days over the end of a month and a leap day", () => {
  expect(quickDays("2028-02-28")).toMatchObject({ tomorrow: "2028-02-29", twoWeeks: "2028-03-13" });
  expect(lastDay("2028-02-29")).toBe("2030-02-28");
});

const evening = Date.UTC(2026, 11, 27, 22, 30);

test("tells the day where the person lives", () => {
  expect(clockIn(evening, "Europe/Istanbul")).toEqual({ date: "2026-12-28", time: "01:30" });
  expect(clockIn(evening, "America/New_York")).toEqual({ date: "2026-12-27", time: "17:30" });
  // Midnight is the start of a day and not the 24th hour of the one before.
  expect(clockIn(Date.UTC(2026, 11, 28), "UTC")).toEqual({ date: "2026-12-28", time: "00:00" });
});

test("names a day of this week and gives the date of a later one", () => {
  const when = (today: string) => whenIn(evening, "UTC", today).replace(/\s/g, " ");
  expect(when("2026-12-27")).toBe("10:30 PM");
  expect(when("2026-12-21")).toBe("Sunday 10:30 PM");
  // The same day of the week one week later would be taken for today.
  expect(when("2026-12-20")).toBe("Dec 27, 10:30 PM");
  expect(when("2025-12-27")).toBe("Dec 27, 2026, 10:30 PM");
});
