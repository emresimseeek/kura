import type { Issue } from "@/api/types";
import { linePath } from "./blocking-lines";
import { type SeenSpans, shiftSpan, spanOf, timelineRows } from "./rows";
import { dayNumber, dayText, periodStart, rangeOf, ticks, zoomAt } from "./scale";

const issue = (id: string, values: Partial<Issue> = {}) =>
  ({ id, parent_id: null, start_date: null, due_date: null, ...values }) as Issue;

describe("days", () => {
  it("are numbers that turn back into the same day", () => {
    for (const day of ["2026-01-01", "2026-03-29", "2028-02-29", "2026-12-31"]) {
      expect(dayText(dayNumber(day))).toBe(day);
    }
    expect(dayNumber("2026-10-26") - dayNumber("2026-10-25")).toBe(1);
  });

  it("find the start of a period and of the next one", () => {
    const day = dayNumber("2026-12-23");
    const start = (unit: "week" | "month" | "quarter", later = 0) =>
      dayText(periodStart(day, unit, 1, later));
    expect(start("week")).toBe("2026-12-21");
    expect(dayText(periodStart(day, "week", 0))).toBe("2026-12-20");
    expect(start("month", 1)).toBe("2027-01-01");
    expect(start("quarter", -1)).toBe("2026-07-01");
  });

  it("have scales without gaps", () => {
    const view = [dayNumber("2026-11-28"), dayNumber("2027-01-03")] as const;
    for (const width of [5, 14, 40]) {
      const { upper, lower } = ticks(zoomAt(width), view, 1);
      for (const line of [upper, lower]) {
        expect(line[0]?.start).toBeLessThanOrEqual(view[0]);
        expect(line.at(-1)?.end).toBeGreaterThan(view[1]);
        for (const [index, period] of line.slice(1).entries()) {
          expect(period.start).toBe(line[index]?.end);
        }
      }
    }
  });

  it("reach a year further than the issues, but no typing error stretches them", () => {
    const today = dayNumber("2026-12-22");
    expect(rangeOf(today, []).map(dayText)).toEqual(["2025-01-01", "2027-12-31"]);
    const wrong = dayNumber("0226-12-22");
    expect(dayText(rangeOf(today, [[wrong, wrong]])[0])).toBe("2006-01-01");
  });
});

describe("rows", () => {
  const issues = [
    issue("late", { due_date: "2026-03-01" }),
    issue("epic"),
    issue("one", { parent_id: "epic", start_date: "2026-01-05", due_date: "2026-01-09" }),
    issue("two", { parent_id: "epic", due_date: "2026-02-01" }),
    issue("idea"),
  ];
  const rows = (list: Issue[], folded: string[] = [], open = true, seen: SeenSpans = new Map()) =>
    timelineRows(list, seen, new Set(folded), open).map((row) => row.id);

  it("put children below their parent, which spans them", () => {
    const all = timelineRows(issues, new Map(), new Set(), true);
    expect(all.map((row) => row.id)).toEqual(["epic", "one", "two", "late", "undated", "idea"]);
    const [epic] = all;
    if (epic?.kind !== "issue" || !epic.span) throw new Error("The epic has no bar");
    expect(epic.span.map(dayText)).toEqual(["2026-01-05", "2026-02-01"]);
    expect(epic.derived).toBe(true);
    expect(rows(issues, ["epic"], false)).toEqual(["epic", "late", "undated"]);
  });

  it("stay in place while their dates change", () => {
    const seen: SeenSpans = new Map();
    rows(issues, [], true, seen);
    const changed = issues.map((item) =>
      item.id === "idea" || item.id === "late" ? { ...item, start_date: "2025-01-01" } : item,
    );
    expect(rows(changed, [], true, seen)).toEqual([
      "epic",
      "one",
      "two",
      "late",
      "undated",
      "idea",
    ]);
  });

  it("begin with an explanation while nothing has a date", () => {
    expect(rows([issue("a"), issue("b")], [], false)).toEqual(["intro", "a", "b"]);
    expect(rows([])).toEqual([]);
  });
});

describe("bars", () => {
  it("last one day with one date, and turn dates in the wrong order", () => {
    const day = dayNumber("2026-05-04");
    expect(spanOf(issue("a", { due_date: "2026-05-04" }))).toEqual([day, day]);
    expect(spanOf(issue("a", { start_date: "2026-05-06", due_date: "2026-05-04" }))).toEqual([
      day,
      day + 2,
    ]);
    expect(spanOf(issue("a"))).toBeNull();
  });

  it("never have their start behind their end", () => {
    expect(shiftSpan([10, 12], "move", -3)).toEqual([7, 9]);
    expect(shiftSpan([10, 12], "start", 5)).toEqual([12, 12]);
    expect(shiftSpan([10, 12], "end", -5)).toEqual([10, 10]);
  });

  it("are joined by lines that end at the blocked one", () => {
    expect(linePath({ x: 0, y: 20 }, { x: 100, y: 60 })).toMatch(/H100$/);
    expect(linePath({ x: 100, y: 60 }, { x: 20, y: 20 })).toMatch(/H20$/);
  });
});
