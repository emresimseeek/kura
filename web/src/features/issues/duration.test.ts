import { formatElapsed } from "./duration";

describe("formatElapsed", () => {
  const hour = 3600;
  it.each([
    [0, "Less than a minute"],
    [59, "Less than a minute"],
    [60, "1 minute"],
    [hour, "1 hour"],
    [2 * hour + 5 * 60 + 59, "2 hours 5 minutes"],
    [24 * hour, "1 day"],
    [24 * hour + 20 * 60, "1 day"],
    [28 * hour, "1 day 4 hours"],
    [9 * 24 * hour + hour, "9 days 1 hour"],
  ])("says %d seconds", (seconds, text) => {
    expect(formatElapsed(seconds)).toBe(text);
  });

  it.each([
    [59, "< 1 min"],
    [hour + 5 * 60 + 59, "1 h 5 min"],
    [60 * hour + 20 * 60, "2 d 12 h"],
  ])("says %d seconds in short", (seconds, text) => {
    expect(formatElapsed(seconds, true)).toBe(text);
  });
});
