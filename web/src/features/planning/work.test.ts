import { describe, expect, it } from "vitest";
import type { Issue, StatusCategory } from "@/api/types";
import { dayReader } from "@/lib/format";
import { makeIssue } from "@/test/fixtures";
import { weeksOf } from "./calendar/period";
import { dateStep, dueOn } from "./timeline-model";
import {
  compareWork,
  countWork,
  daysIn,
  epicFinder,
  hasRow,
  lateBefore,
  longWork,
  undatedWork,
  type WorkContext,
  workByDay,
  workByEpic,
  workNumbers,
  workOf,
} from "./work";

const today = "2026-12-23";
const at = (time: string) => Date.parse(time);

let last = 0;
function issue(values: Partial<Issue> = {}): Issue {
  last += 1;
  const id = `issue-${last}`;
  return makeIssue({ id, number: last, rank: String(last).padStart(4, "0"), ...values });
}
const on = (day: string, values: Partial<Issue> = {}) =>
  issue({ start_date: day, due_date: day, ...values });

/** The status of these issues has the name of its category. */
const context = (timeZone = "UTC", day = today): WorkContext => ({
  today: day,
  dayOf: dayReader(timeZone),
  category: ({ status_id }) => status_id as StatusCategory,
});
const work = (values: Partial<Issue> = {}, zone?: string) => workOf(issue(values), context(zone));
const all = (...issues: Issue[]) => issues.map((one) => workOf(one, context()));
const titles = (works: { issue: Issue }[] | undefined) => works?.map((one) => one.issue.title);

const run = { run_started_at: at("2026-12-23T11:00:00Z") };
const question = { waits_for: "question", waits_since: at("2026-12-23T09:00:00Z") } as const;
const weeks = { start_date: "2026-12-14", due_date: "2027-01-08" };

describe("workOf", () => {
  it("takes the first group that holds", () => {
    const past = { start_date: "2026-12-20", due_date: "2026-12-21" };
    const finished = { resolved_at: at("2026-12-22T10:00:00Z") };
    expect(work({ ...past, ...run, ...question, ...finished })).toMatchObject({
      group: "done",
      day: "2026-12-22",
      overdue: false,
    });
    expect(work({ ...past, ...run, ...question })).toMatchObject({
      group: "waiting",
      day: today,
      since: question.waits_since,
      overdue: true,
    });
    expect(work({ ...past, ...run })).toMatchObject({
      group: "running",
      day: today,
      since: run.run_started_at,
      overdue: true,
    });
    // The status alone can have been forgotten.
    expect(work({ ...past, status_id: "in_progress" })).toMatchObject({
      group: "late",
      day: "2026-12-21",
      since: null,
    });
    expect(work({ due_date: today, status_id: "todo" })).toMatchObject({
      group: "planned",
      day: today,
      overdue: false,
    });
  });

  it("shows work in progress today, unless its agent rests", () => {
    const later = { due_date: "2026-12-25", status_id: "in_progress" };
    expect(work(later)).toMatchObject({ group: "running", day: today, since: null });
    for (const agent_state of ["stopped", "queued"] as const) {
      expect(work({ ...later, agent_state })).toMatchObject({
        group: "planned",
        day: "2026-12-25",
      });
    }
  });

  it("does not need a date for what waits or runs", () => {
    expect(work(question).day).toBe(today);
    expect(work({ status_id: "in_progress" }).day).toBe(today);
    expect(work({ status_id: "todo" })).toMatchObject({ group: "planned", day: null, long: false });
  });

  it("knows work with one date, or with both the wrong way round", () => {
    expect(work({ due_date: "2026-12-26" }).day).toBe("2026-12-26");
    expect(work({ start_date: "2026-12-26" }).day).toBe("2026-12-26");
    // Nothing says when it had to be finished, so it is not late.
    expect(work({ start_date: "2026-12-01" })).toMatchObject({ group: "planned", day: today });
    expect(work({ start_date: "2026-12-28", due_date: "2026-12-26" })).toMatchObject({
      day: "2026-12-26",
      span: ["2026-12-26", "2026-12-28"],
    });
  });

  it("keeps work over more than a week apart, while it is only planned or in progress", () => {
    const week = { start_date: "2026-12-24", due_date: "2026-12-30" };
    expect(work(week)).toMatchObject({ long: false, day: "2026-12-30" });
    expect(work({ ...week, due_date: "2026-12-31" })).toMatchObject({ long: true, day: null });
    expect(work({ ...weeks, status_id: "in_progress" })).toMatchObject({
      group: "running",
      long: true,
      day: null,
    });
    expect(work({ ...weeks, ...run })).toMatchObject({ long: false, day: today });
    expect(work({ ...weeks, due_date: "2026-12-22" })).toMatchObject({
      group: "late",
      long: false,
    });
    const resolved_at = at("2026-12-22T10:00:00Z");
    expect(work({ ...weeks, resolved_at })).toMatchObject({ long: false, day: "2026-12-22" });
  });

  it("finishes on the day it was where the person is", () => {
    const resolved_at = at("2026-12-22T21:30:00Z");
    const planned = { start_date: "2026-12-24", due_date: "2026-12-24" };
    expect(work({ ...planned, resolved_at }, "UTC").day).toBe("2026-12-22");
    expect(work({ ...planned, resolved_at }, "Europe/Istanbul").day).toBe("2026-12-23");
    expect(work({ resolved_at }, "Pacific/Kiritimati").day).toBe("2026-12-23");
    expect(work({ resolved_at: at("2026-12-22T09:59:59Z") }, "Pacific/Pago_Pago").day).toBe(
      "2026-12-21",
    );
    // The very moment of midnight belongs to the new day.
    expect(work({ resolved_at: at("2026-12-23T00:00:00Z") }).day).toBe("2026-12-23");
    expect(work({ resolved_at: at("2026-12-22T23:59:59.999Z") }).day).toBe("2026-12-22");
  });

  it("finishes at once after a click, before the server says when", () => {
    expect(work({ ...weeks, status_id: "done" })).toMatchObject({ group: "done", day: today });
  });
});

describe("changed clocks", () => {
  it("leave the days as they are", () => {
    const berlin = dayReader("Europe/Berlin");
    // The night of 25 October has 02:30 twice, and ends an hour later than others.
    expect(berlin(at("2026-10-24T21:59:59Z"))).toBe("2026-10-24");
    expect(berlin(at("2026-10-24T22:00:00Z"))).toBe("2026-10-25");
    expect(berlin(at("2026-10-25T00:30:00Z"))).toBe("2026-10-25");
    expect(berlin(at("2026-10-25T01:30:00Z"))).toBe("2026-10-25");
    expect(berlin(at("2026-10-25T22:59:59Z"))).toBe("2026-10-25");
    expect(berlin(at("2026-10-25T23:00:00Z"))).toBe("2026-10-26");
    // In Cairo this day begins at one o'clock.
    const cairo = dayReader("Africa/Cairo");
    expect(cairo(at("2026-04-23T21:59:59Z"))).toBe("2026-04-23");
    expect(cairo(at("2026-04-23T22:00:00Z"))).toBe("2026-04-24");
  });

  it("count no day more or less", () => {
    // The tests run in St. John's, whose clocks change on 8 March and 1 November.
    expect(daysIn(["2026-03-07", "2026-03-09"])).toBe(3);
    expect(daysIn(["2026-10-31", "2026-11-02"])).toBe(3);
    expect(
      dueOn(issue({ start_date: "2026-03-06", due_date: "2026-03-07" }), "2026-03-09"),
    ).toEqual(expect.objectContaining({ start_date: "2026-03-08", due_date: "2026-03-09" }));
  });
});

it("puts a day into the week of the person", () => {
  const ends = (start: 0 | 1 | 6) => {
    const [week = []] = weeksOf("2026-12-27", "week", start);
    return [week[0], week.at(-1), week.length];
  };
  expect(ends(1)).toEqual(["2026-12-21", "2026-12-27", 7]);
  expect(ends(0)).toEqual(["2026-12-27", "2027-01-02", 7]);
  expect(ends(6)).toEqual(["2026-12-26", "2027-01-01", 7]);
  expect(weeksOf("2026-03-08", "week", 0)[0]?.[6]).toBe("2026-03-14");
});

describe("the days", () => {
  it("hold every issue once, in the order of what needs a person", () => {
    const later = { waits_for: "status", waits_since: at("2026-12-23T12:00:00Z") } as const;
    const works = all(
      on(today, { title: "planned" }),
      on(today, { title: "first done", resolved_at: at("2026-12-23T07:00:00Z") }),
      on(today, { title: "last done", resolved_at: at("2026-12-23T08:00:00Z") }),
      on(today, { title: "status only", status_id: "in_progress" }),
      issue({ title: "runs", ...run }),
      issue({ title: "others wait", ...question }),
      issue({ title: "you wait", ...later, waits_for_you: true }),
      on("2026-12-24", { title: "tomorrow" }),
      issue({ title: "long", ...weeks }),
      issue({ title: "undated" }),
    );
    const days = workByDay(works);
    expect([...days.keys()].sort()).toEqual([today, "2026-12-24"]);
    expect(titles(days.get(today))).toEqual([
      "you wait",
      "others wait",
      "runs",
      "status only",
      "planned",
      "last done",
      "first done",
    ]);
    expect(countWork(days.get(today) ?? [])).toEqual({
      waiting: 2,
      running: 2,
      late: 0,
      planned: 1,
      done: 2,
    });
    expect(titles(undatedWork(works))).toEqual(["undated"]);
    expect(titles(longWork(works, "2026-12-21", "2026-12-27"))).toEqual(["long"]);
    expect(longWork(works, "2027-01-09", "2027-01-15")).toEqual([]);
    expect(longWork(works, "2027-01-08", "2027-01-14")).toHaveLength(1);
  });

  it("keep what is late from before in mind, the oldest first", () => {
    const works = all(
      on("2026-12-21", { title: "this week" }),
      on("2026-12-18", { title: "last week" }),
      on("2026-11-02", { title: "long ago" }),
      on("2026-12-18", { title: "finished", resolved_at: at("2026-12-18T07:00:00Z") }),
    );
    expect(titles(lateBefore(works, "2026-12-21"))).toEqual(["long ago", "last week"]);
  });

  it("sort the same list always the same", () => {
    const works = all(on(today), on(today), on(today));
    expect(works.toReversed().sort(compareWork)).toEqual(works);
  });
});

it("counts on the timeline what has no row", () => {
  const works = all(
    on(today, { title: "done", resolved_at: at("2026-12-23T07:00:00Z") }),
    on("2026-12-28", { title: "done early", resolved_at: at("2026-12-21T07:00:00Z") }),
    on(today, { title: "planned" }),
    on("2026-12-26", { title: "on Saturday" }),
    on("2026-12-20", { title: "late" }),
    issue({ title: "waits", ...question }),
    issue({ title: "long", ...weeks }),
    issue({ title: "undated" }),
  );
  expect(titles(works.filter(hasRow))).toEqual(["late", "waits", "long"]);
  const days = workNumbers(works, (day) => day);
  expect([...days.keys()].sort()).toEqual(["2026-12-21", today, "2026-12-26"]);
  expect(titles(days.get(today)?.done)).toEqual(["done"]);
  expect(titles(days.get(today)?.planned)).toEqual(["planned"]);
  const month = workNumbers(works, (day) => day.slice(0, 7)).get("2026-12");
  expect([month?.done.length, month?.planned.length]).toEqual([2, 2]);
});

describe("the epics", () => {
  const epic = issue({ id: "epic", title: "Epic", rank: "b" });
  const first = issue({ id: "first", title: "First", rank: "a" });

  it("are found over several issues, and behind a filter", () => {
    const task = issue({ id: "task", parent_id: "epic", epic_id: "epic" });
    const sub = issue({ parent_id: "task", epic_id: "first" });
    // The task is loaded and knows better than what the subtask came with.
    expect(epicFinder([task, sub], [epic, first])(sub)).toBe("epic");
    expect(epicFinder([sub], [epic, first])(sub)).toBe("first");
    expect(epicFinder([], [epic])(issue())).toBeNull();
    expect(epicFinder([], [epic])(epic)).toBeNull();
  });

  it("do not hang on a circle of parents", () => {
    const one = issue({ id: "one", parent_id: "two" });
    const two = issue({ id: "two", parent_id: "one" });
    expect(epicFinder([one, two], [])(one)).toBeNull();
  });

  it("stand in the order of the project, and what has none comes last", () => {
    const rows = workByEpic(
      all(
        issue({ title: "alone" }),
        issue({ title: "below", parent_id: "epic" }),
        issue({ title: "of an epic that is not loaded", parent_id: "new", epic_id: "new" }),
        epic,
      ),
      [epic, first],
    );
    expect(rows.map((row) => [row.epic?.title, titles(row.works)])).toEqual([
      ["First", []],
      ["Epic", ["below"]],
      [undefined, ["alone", "of an epic that is not loaded"]],
    ]);
    expect(workByEpic([], [])).toEqual([]);
  });
});

describe("a change of the dates", () => {
  const key = (name: string, values = {}) =>
    dateStep({
      key: name,
      shiftKey: true,
      altKey: false,
      ctrlKey: false,
      metaKey: false,
      ...values,
    });

  it("comes from the keys", () => {
    expect(key("ArrowLeft")).toEqual({ mode: "move", by: -1 });
    expect(key("ArrowDown", { altKey: true })).toEqual({ mode: "end", by: 7 });
    expect(key("ArrowRight", { ctrlKey: true })).toEqual({ mode: "start", by: 1 });
    expect(key("ArrowRight", { shiftKey: false })).toBeNull();
    expect(key("Enter")).toBeNull();
  });

  it("comes from a day on which the issue is put", () => {
    const { id, ...days } = dueOn(
      issue({ start_date: "2026-12-21", due_date: "2026-12-23" }),
      "2027-01-01",
    ) ?? { id: "" };
    expect(days).toEqual({ start_date: "2026-12-30", due_date: "2027-01-01" });
    // One date stays one date.
    expect(dueOn(issue({ id, due_date: today }), "2026-12-24")).toEqual({
      id,
      due_date: "2026-12-24",
    });
    expect(dueOn(issue(), today)).toMatchObject({ start_date: today, due_date: today });
    expect(dueOn(on(today), today)).toBeNull();
  });
});
