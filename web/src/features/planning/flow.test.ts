import { expect, test } from "vitest";
import { unitOf, usualText } from "./flow";

const hour = 3_600;

test("measures in the largest unit that gives whole steps", () => {
  expect(unitOf([null, 72 * hour, hour]).name).toBe("days");
  expect(unitOf([47 * hour, null]).name).toBe("hours");
  expect(unitOf([hour]).name).toBe("minutes");
  expect(unitOf([null, null]).name).toBe("minutes");
});

test("says the usual time as one sentence, however short it is", () => {
  expect(usualText(59)).toBe("Usual time from start to done: less than a minute.");
  expect(usualText(26 * hour)).toBe("Usual time from start to done: 1 day 2 hours.");
});
