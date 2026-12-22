import { describe, expect, it } from "vitest";
import { daysOf, noDates, whenChange, withDays, withDue, withStart } from "./when";

const today = "2026-03-10";

describe("when", () => {
  it("counts both days", () => {
    expect(daysOf({ start: today, due: today })).toBe(1);
    expect(daysOf({ start: "2026-03-28", due: "2026-04-03" })).toBe(7);
    expect(daysOf({ start: today, due: null })).toBeNull();
    expect(daysOf({ start: today, due: "2026-03-09" })).toBeNull();
  });

  it("fills the date that is missing", () => {
    expect(withDays(noDates, 1, today)).toEqual({ start: today, due: today });
    expect(withDays(noDates, 7, today)).toEqual({ start: today, due: "2026-03-16" });
    expect(withDays({ start: "2026-02-27", due: "2026-12-01" }, 3, today)).toEqual({
      start: "2026-02-27",
      due: "2026-03-01",
    });
    expect(withDays({ start: null, due: "2026-03-20" }, 3, today)).toEqual({
      start: "2026-03-18",
      due: "2026-03-20",
    });
  });

  it("never lets the start be after the due date", () => {
    const when = { start: "2026-03-10", due: "2026-03-12" };
    expect(withStart(when, "2026-03-11")).toEqual({ start: "2026-03-11", due: "2026-03-12" });
    expect(withStart(when, "2026-03-20")).toEqual({ start: "2026-03-20", due: "2026-03-22" });
    expect(withStart(when, "2026-03-11", true)).toEqual({ start: "2026-03-11", due: "2026-03-13" });
    expect(withDue(when, "2026-03-02")).toEqual({ start: "2026-02-28", due: "2026-03-02" });
    expect(withStart({ start: null, due: today }, "2026-03-15")).toEqual({
      start: "2026-03-15",
      due: "2026-03-15",
    });
    expect(withDue(when, null)).toEqual({ start: "2026-03-10", due: null });
  });

  it("sends only what changed", () => {
    const when = { start: today, due: "2026-03-12" };
    expect(whenChange(when, { start: today, due: null })).toEqual({ due_date: "" });
    expect(whenChange(when, when)).toEqual({});
  });
});
