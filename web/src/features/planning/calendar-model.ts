import type { Issue } from "@/api/types";

/** The first and last day of an issue, or null without dates. One date alone is one day. */
export function daySpan(issue: Pick<Issue, "start_date" | "due_date">): [string, string] | null {
  const start = issue.start_date ?? issue.due_date;
  const end = issue.due_date ?? issue.start_date;
  if (!start || !end) return null;
  // YYYY-MM-DD sorts like the days it names.
  return start <= end ? [start, end] : [end, start];
}

/** The part of an issue that falls into one week. */
export interface Bar {
  issue: Issue;
  /** The row inside the week, from 0. */
  lane: number;
  /** The columns it covers, 0 to 6, both included. */
  from: number;
  to: number;
  /** It began in an earlier week, or goes on in a later one. */
  before: boolean;
  after: boolean;
}

/** Puts the issues of one week into rows: earlier first, then longer, each in the first free row. */
export function weekBars(issues: Issue[], days: string[]): Bar[] {
  const first = days[0] ?? "";
  const last = days.at(-1) ?? "";
  const here = issues
    .flatMap((issue) => {
      const span = daySpan(issue);
      return span && span[0] <= last && span[1] >= first ? [{ issue, span }] : [];
    })
    .sort(
      (a, b) =>
        a.span[0].localeCompare(b.span[0]) ||
        b.span[1].localeCompare(a.span[1]) ||
        a.issue.number - b.issue.number,
    );
  // The last column that is taken in each row.
  const taken: number[] = [];
  return here.map(({ issue, span: [start, end] }) => {
    const before = start < first;
    const after = end > last;
    const from = before ? 0 : days.indexOf(start);
    const to = after ? days.length - 1 : days.indexOf(end);
    const free = taken.findIndex((column) => column < from);
    const lane = free < 0 ? taken.length : free;
    taken[lane] = to;
    return { issue, lane, from, to, before, after };
  });
}
