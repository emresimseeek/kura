import { describe, expect, it } from "vitest";
import type { Issue } from "@/api/types";
import { dayReader } from "@/lib/format";
import { makeIssue } from "@/test/fixtures";
import { type Work, workOf } from "../work";
import { epicNumbers, linesOf, type Section, sectionsOf, stepFrom } from "./week-lines";

const today = "2026-12-23";
const week = [21, 22, 23, 24, 25, 26, 27].map((day) => `2026-12-${day}`);

function work(id: string, due: string | null, values: Partial<Issue> = {}): Work {
  const issue = makeIssue({ id, rank: id, start_date: due, due_date: due, ...values });
  return workOf(issue, { today, dayOf: dayReader("UTC"), category: () => "todo" });
}
const finished = (id: string, day: string) =>
  work(id, null, { resolved_at: Date.parse(`${day}T10:00:00Z`) });

const works = [
  work("asks", null, { waits_for: "question", waits_since: 1 }),
  work("late", "2026-12-21"),
  work("forgotten", "2026-12-15"),
  work("next", "2026-12-24"),
  work("weeks", "2027-01-08", { start_date: "2026-12-14" }),
  finished("monday", "2026-12-21"),
  finished("tuesday", "2026-12-22"),
  finished("now", today),
];
const none = new Map<string, boolean>();
const first = ({ id }: Section) => id === today;
const ids = (opened = none, create = false) =>
  linesOf(sectionsOf(works, week, today), opened, { first, today, create }).map(({ id }) => id);

describe("the lines of a week", () => {
  it("opens today at first, with finished work folded", () => {
    expect(ids()).toEqual([
      "earlier",
      "2026-12-21",
      "2026-12-22",
      "2026-12-23",
      "issue:asks",
      "done:2026-12-23",
      "2026-12-24",
      "2026-12-25",
      "2026-12-26",
      "2026-12-27",
      "long",
    ]);
  });

  it("shows every issue once when all is open", () => {
    const sections = sectionsOf(works, week, today);
    const opened = new Map(
      sections.flatMap(({ id }) => [[id, true] as const, [`done:${id}`, true]]),
    );
    const shown = ids(opened).filter((id) => id.startsWith("issue:"));
    expect(shown.toSorted()).toEqual(works.map(({ issue }) => `issue:${issue.id}`).toSorted());
  });

  it("says what is late from before only in the week of today", () => {
    const next = week.map((day) => day.replace("-12-2", "-11-2"));
    expect(sectionsOf(works, next, today).map(({ id }) => id)).toEqual(next);
  });

  it("does not fold finished work on a day that has nothing else", () => {
    const opened = new Map([
      ["2026-12-21", true],
      ["2026-12-22", true],
      ["2026-12-26", true],
    ]);
    const lines = ids(opened, true);
    expect(lines).toContain("issue:tuesday");
    expect(lines).not.toContain("done:2026-12-22");
    expect(lines).toContain("done:2026-12-21");
    expect(lines).not.toContain("issue:monday");
    // A day without work has nothing to open.
    expect(lines).toContain("new:2026-12-22");
    expect(lines).not.toContain("new:2026-12-26");
  });
});

describe("stepFrom", () => {
  const lines = linesOf(sectionsOf(works, week, today), new Map([["done:2026-12-23", true]]), {
    first,
    today,
  });
  const step = (id: string, key: string) => stepFrom(lines, id, key);

  it("goes through days and issues, and at the ends into the next week", () => {
    expect(step("2026-12-23", "ArrowDown")).toEqual({ to: "issue:asks" });
    expect(step("2026-12-24", "ArrowUp")).toEqual({ to: "issue:now" });
    expect(step("long", "ArrowDown")).toEqual({ day: "2026-12-28" });
    expect(step("earlier", "ArrowUp")).toEqual({ day: "2026-12-20" });
    expect(step("issue:asks", "Home")).toEqual({ to: "2026-12-21" });
    expect(step("issue:asks", "End")).toEqual({ to: "2026-12-27" });
    expect(step("issue:asks", "PageDown")).toEqual({ day: "2026-12-30" });
  });

  it("opens to the right, and closes or goes back to the left", () => {
    expect(step("2026-12-24", "ArrowRight")).toEqual({ set: "2026-12-24", open: true });
    expect(step("2026-12-23", "ArrowRight")).toEqual({ to: "issue:asks" });
    expect(step("2026-12-26", "ArrowRight")).toBeNull();
    expect(step("issue:now", "ArrowLeft")).toEqual({ to: "done:2026-12-23" });
    expect(step("done:2026-12-23", "ArrowLeft")).toEqual({ set: "done:2026-12-23", open: false });
    const past = linesOf(sectionsOf(works, week, today), new Map([["2026-12-22", true]]), {
      first,
      today,
    });
    expect(stepFrom(past, "issue:tuesday", "ArrowLeft")).toEqual({ to: "2026-12-22" });
    expect(step("issue:asks", "ArrowLeft")).toEqual({ to: "2026-12-23" });
    expect(step("2026-12-23", "ArrowLeft")).toEqual({ set: "2026-12-23", open: false });
    expect(step("2026-12-24", "ArrowLeft")).toBeNull();
    expect(step("2026-12-24", "Enter")).toBeNull();
  });
});

it("counts finished work by epic, what is below none at the end", () => {
  const epics: Record<string, string> = { a: "fares", b: "refunds", c: "refunds" };
  const some = ["a", "b", "c", "d", "e", "f"].map((id) => finished(id, today));
  expect(epicNumbers(some, ({ id }) => epics[id] ?? null)).toEqual([
    ["refunds", 2],
    ["fares", 1],
    [null, 3],
  ]);
});
