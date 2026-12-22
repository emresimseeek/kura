import type { Issue, Sprint } from "@/api/types";

/** The first and last day of an issue, or null without dates. One date alone is one day. */
export function daySpan(issue: Pick<Issue, "start_date" | "due_date">): [string, string] | null {
  const start = issue.start_date ?? issue.due_date;
  const end = issue.due_date ?? issue.start_date;
  if (!start || !end) return null;
  // YYYY-MM-DD sorts like the days it names.
  return start <= end ? [start, end] : [end, start];
}

/** What of something with a first and a last day falls into one week. */
export interface Piece {
  /** The row inside the week, from 0. */
  lane: number;
  /** The columns it covers, 0 to 6, both included. */
  from: number;
  to: number;
  /** It began in an earlier week, or goes on in a later one. */
  before: boolean;
  after: boolean;
}

export interface Bar extends Piece {
  issue: Issue;
}

export interface SprintPiece extends Piece {
  sprint: Sprint;
}

type Span = [string, string];

/** Puts each one into the first row that is free for it. Those outside of the days are left out. */
function pack<T>(items: { item: T; span: Span }[], days: string[]): (Piece & { item: T })[] {
  const first = days[0] ?? "";
  const last = days.at(-1) ?? "";
  // The last column that is taken in each row.
  const taken: number[] = [];
  return items
    .filter(({ span }) => span[0] <= last && span[1] >= first)
    .map(({ item, span: [start, end] }) => {
      const before = start < first;
      const after = end > last;
      const from = before ? 0 : days.indexOf(start);
      const to = after ? days.length - 1 : days.indexOf(end);
      const free = taken.findIndex((column) => column < from);
      const lane = free < 0 ? taken.length : free;
      taken[lane] = to;
      return { item, lane, from, to, before, after };
    });
}

/**
 * The issues of one week in rows: earlier first, then longer, then open before finished. The one
 * given as `top` comes before all others.
 */
export function weekBars(issues: Issue[], days: string[], top?: string): Bar[] {
  const spans = issues.flatMap((issue) => {
    const span = daySpan(issue);
    return span ? [{ item: issue, span }] : [];
  });
  spans.sort(
    (a, b) =>
      Number(b.item.id === top) - Number(a.item.id === top) ||
      a.span[0].localeCompare(b.span[0]) ||
      b.span[1].localeCompare(a.span[1]) ||
      Number(a.item.resolved_at !== null) - Number(b.item.resolved_at !== null) ||
      a.item.number - b.item.number,
  );
  return pack(spans, days).map(({ item: issue, ...piece }) => ({ issue, ...piece }));
}

/** The bars that fit into a number of rows, and for each day how many do not. */
export function fitBars(
  bars: Bar[],
  days: number,
  rows: number,
): { shown: Bar[]; hidden: number[] } {
  const covers = (bar: Bar, day: number) => bar.from <= day && bar.to >= day;
  const columns = Array.from({ length: days }, (_, day) => day);
  // A day with more than fits gives its last row to the number of the others.
  const full = columns.map((day) => bars.some((bar) => bar.lane >= rows && covers(bar, day)));
  const shown = bars.filter(
    (bar) =>
      bar.lane < rows - 1 ||
      (bar.lane === rows - 1 && !columns.some((day) => full[day] && covers(bar, day))),
  );
  const hidden = columns.map(
    (day) => bars.filter((bar) => covers(bar, day) && !shown.includes(bar)).length,
  );
  return { shown, hidden };
}

/** The sprints with both dates that touch a week. */
export function weekSprints(sprints: Sprint[], days: string[]): SprintPiece[] {
  const spans = sprints.flatMap((sprint) =>
    sprint.start_date && sprint.end_date
      ? [{ item: sprint, span: [sprint.start_date, sprint.end_date] as Span }]
      : [],
  );
  spans.sort((a, b) => a.span[0].localeCompare(b.span[0]));
  return pack(spans, days).map(({ item: sprint, ...piece }) => ({ sprint, ...piece }));
}

/** The day with an issue that is closest to a time without any: the next one, or the last before. */
export function nearestDay(issues: Issue[], first: string, last: string): string | null {
  const spans = issues.map(daySpan).filter((span) => span !== null);
  const later = spans.map(([start]) => start).filter((day) => day > last);
  const earlier = spans.map(([, end]) => end).filter((day) => day < first);
  return later.sort()[0] ?? earlier.sort().at(-1) ?? null;
}
