import { expect, test } from "vitest";
import { unitOf } from "./flow";

const hour = 3_600;

test("measures in the largest unit that gives whole steps", () => {
  expect(unitOf([null, 72 * hour, hour]).name).toBe("days");
  expect(unitOf([47 * hour, null]).name).toBe("hours");
  expect(unitOf([hour]).name).toBe("minutes");
  expect(unitOf([null, null]).name).toBe("minutes");
});
