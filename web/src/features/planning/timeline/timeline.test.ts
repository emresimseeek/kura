import type { Issue } from "@/api/types";
import { makeIssue } from "@/test/fixtures";
import { type Work, workByEpic, workOf } from "../work";
import { linePath } from "./blocking-lines";
import { cellsOf, type RowOptions, shiftSpan, spanOf, timelineRows } from "./rows";
import {
  dayNumber,
  dayText,
  openingDay,
  periodStart,
  rangeOf,
  ticks,
  timeScale,
  zoomAt,
} from "./scale";

const today = "2026-12-23";
const issue = (id: string, values: Partial<Issue> = {}) =>
  makeIssue({ id, key: `APP-${id}`, title: id, rank: id, ...values });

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
    for (const width of [3, 14, 45]) {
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

describe("pixels", () => {
  const day = dayNumber(today);
  const range = [day - 100, day + 100] as const;

  it("turn into days and back, before, in and after a today of its own width", () => {
    const scale = timeScale(range, day, 40, 160);
    expect([day - 1, day, day + 0.5, day + 1, day + 2].map(scale.placeOf)).toEqual([
      3960, 4000, 4080, 4160, 4200,
    ]);
    for (const place of [day - 100, day - 0.25, day, day + 0.75, day + 1, day + 3.5]) {
      expect(scale.dayAt(scale.placeOf(place))).toBeCloseTo(place, 9);
    }
    expect(scale.width).toBe(200 * 40 + 160);
  });

  it("are the same for every day where a place is longer than a day", () => {
    const scale = timeScale(range, day, 14, 160);
    expect(scale.placeOf(day + 1) - scale.placeOf(day)).toBe(14);
  });

  it("begin with the week, and always with a day before today", () => {
    const opens = (date: string, room: number) => {
      const own = dayNumber(date);
      const scale = timeScale([own - 100, own + 100], own, 45, room < 300 ? 112 : 164);
      return dayText(openingDay(scale, room, 1));
    };
    expect(opens("2026-12-23", 746)).toBe("2026-12-21");
    expect(opens("2026-12-21", 746)).toBe("2026-12-20");
    // On a phone, and at the end of a week where there is little room.
    expect(opens("2026-12-23", 210)).toBe("2026-12-22");
    expect(opens("2026-12-27", 400)).toBe("2026-12-26");
  });
});

describe("rows", () => {
  const work = (item: Issue): Work =>
    workOf(item, {
      today,
      dayOf: (at) => new Date(at).toISOString().slice(0, 10),
      category: () => "todo",
    });
  const epics = [issue("e1"), issue("e2"), issue("e3", { resolved_at: 1 })];
  const late = issue("late", { parent_id: "e1", due_date: "2026-12-21" });
  const waits = issue("waits", { parent_id: "e1", waits_for: "question", waits_since: 1 });
  const planned = issue("planned", { parent_id: "e2", due_date: "2026-12-28" });
  const done = issue("done", { parent_id: "e2", resolved_at: Date.parse("2026-12-22T10:00Z") });
  const idea = issue("idea", { parent_id: "e2" });
  const issues = [late, waits, planned, done, idea];
  const rows = (list: Issue[], options: Partial<RowOptions> = {}, above = epics) =>
    timelineRows({
      groups: workByEpic(list.map(work), above),
      otherId: "none",
      held: new Map(),
      folded: new Set(),
      undatedOpen: null,
      everyRow: false,
      finishedEpics: false,
      found: null,
      ...options,
    }).map(({ id }) => id);

  it("are what waits or is late below each epic, and all else is a number", () => {
    expect(rows(issues)).toEqual(["e1", "waits", "late", "e2", "undated"]);
    expect(rows(issues, { folded: new Set(["e1"]), undatedOpen: true })).toEqual([
      "e1",
      "e2",
      "undated",
      "idea",
    ]);
    expect(rows(issues, { everyRow: true })).toEqual([
      "e1",
      "waits",
      "late",
      "e2",
      "planned",
      "undated",
    ]);
  });

  it("leave out finished epics, but not what is open below them", () => {
    expect(rows(issues, { finishedEpics: true })).toContain("e3");
    expect(rows([{ ...late, parent_id: "e3" }])).toEqual(["e1", "e2", "e3", "late"]);
  });

  it("show with a filter only the epics with something found", () => {
    expect(rows([late], { found: new Set(["late"]) })).toEqual(["e1", "late"]);
    expect(rows([], { found: new Set(["e2"]) })).toEqual(["e2"]);
  });

  it("stay in place while their dates change, until the issue goes on", () => {
    const held = new Map([late, idea].map((item) => [item.id, work(item)]));
    const undatedOpen = true;
    const before = rows(issues, { undatedOpen });
    const moved = { ...late, due_date: "2026-12-30" };
    const dated = { ...idea, start_date: "2026-12-24", due_date: "2026-12-26" };
    expect(rows([moved, waits, planned, done, dated], { held, undatedOpen })).toEqual(before);
    const finished = { ...moved, resolved_at: 1 };
    expect(rows([finished, waits, planned, done, dated], { held, undatedOpen })).not.toContain(
      "late",
    );
  });

  it("begin with an explanation while nothing has a date", () => {
    expect(rows([idea, issue("other")], {}, [])).toEqual(["intro", "idea", "other"]);
    expect(rows([idea])).toEqual(["intro", "e1", "e2", "undated", "idea"]);
    expect(rows([], {}, [])).toEqual([]);
  });

  it("have numbers by day, week or month", () => {
    const works = [...issues, issue("soon", { due_date: today })].map(work);
    const cells = (zoom: "days" | "weeks" | "months") =>
      cellsOf(works, zoom, 1).map((cell) => [
        dayText(cell.start),
        cell.done.length,
        cell.planned.length,
      ]);
    expect(cells("days")).toEqual([
      ["2026-12-22", 1, 0],
      ["2026-12-23", 0, 1],
      ["2026-12-28", 0, 1],
    ]);
    expect(cells("weeks")).toEqual([
      ["2026-12-21", 1, 1],
      ["2026-12-28", 0, 1],
    ]);
    expect(cells("months")).toEqual([["2026-12-01", 1, 2]]);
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
