import type { Issue, ProjectLink } from "@/api/types";
import { daySpan } from "../calendar-model";
import type { Mode } from "../timeline-model";
import { compareWork, type EpicWork, hasRow, undatedWork, type Work, workNumbers } from "../work";
import { dayNumber, dayText, type Period, placeAt, type Span, type Zoom } from "./scale";

/** An epic, or all that is below none. Its lane has the numbers. */
export interface EpicRow {
  kind: "epic";
  id: string;
  /** Null for what is below none. */
  epic: Issue | null;
  /** All work below it, also what has a row of its own. */
  works: Work[];
  /** Whether there are rows below it that can be folded. */
  parent: boolean;
  open: boolean;
}

export interface IssueRow {
  kind: "issue";
  id: string;
  issue: Issue;
  work: Work;
  /** The dates it has, whatever its bar shows. */
  span: Span | null;
  bar: BarKind | null;
}

/** What waits or runs has its bar where the present is, and all other work on its dates. */
export type BarKind = "now" | "dates";

export type Row =
  | EpicRow
  | IssueRow
  /** Says how to begin, while no issue has a date. */
  | { kind: "intro"; id: "intro" }
  /** The heading of the issues without dates. */
  | { kind: "undated"; id: "undated"; count: number; open: boolean };

/** One date alone is one day. */
export function spanOf(issue: Pick<Issue, "start_date" | "due_date">): Span | null {
  const span = daySpan(issue);
  return span && [dayNumber(span[0]), dayNumber(span[1])];
}

function barOf({ group, since, span }: Work): BarKind | null {
  if (group === "waiting" || since !== null) return "now";
  if (span) return "dates";
  return group === "running" ? "now" : null;
}

/**
 * The work as it was before its dates were changed here. A row keeps its place and does not become a
 * number under the hand that moves its bar.
 */
export type HeldWork = ReadonlyMap<string, Work>;

export interface RowOptions {
  groups: EpicWork[];
  /** Names the row for what is below no epic. */
  otherId: string;
  held: HeldWork;
  folded: ReadonlySet<string>;
  /** Null until somebody folds or unfolds the issues without dates. */
  undatedOpen: boolean | null;
  /** Planned work has rows too. */
  everyRow: boolean;
  finishedEpics: boolean;
  /** With a filter, what it found. Epics without any of it are left out. */
  found: ReadonlySet<string> | null;
}

const isUndated = (work: Work) => undatedWork([work]).length > 0;

/** The epics in the order of the project, each with its rows below it, and at the end what has no date. */
export function timelineRows(options: RowOptions): Row[] {
  const { groups, otherId, held, folded, undatedOpen, everyRow, finishedEpics, found } = options;
  /** The work that decides about the place. It is over when the issue itself goes on. */
  const placed = (work: Work): Work => {
    const before = held.get(work.issue.id);
    return before && (before.group === work.group || !hasRow(work)) ? before : work;
  };
  /** What goes on over weeks comes last, because nothing about it is urgent. */
  const inOrder = (works: Work[]) =>
    works.sort((one, other) => {
      const [a, b] = [placed(one), placed(other)];
      return Number(a.long) - Number(b.long) || compareWork(a, b);
    });
  const rowOf = (work: Work): IssueRow => ({
    kind: "issue",
    id: work.issue.id,
    issue: work.issue,
    work,
    span: spanOf(work.issue),
    bar: barOf(work),
  });
  const isShown = ({ epic, works }: EpicWork) => {
    // What has no date stands at the end anyway.
    if (!epic) return works.some((work) => !isUndated(placed(work)));
    if (found) return works.length > 0 || found.has(epic.id);
    // Whatever is still open below a finished epic must not get lost with it.
    return (
      finishedEpics || epic.resolved_at === null || works.some(({ group }) => group !== "done")
    );
  };

  const epics = groups.filter(isShown).flatMap(({ epic, works }): Row[] => {
    const id = epic?.id ?? otherId;
    const own = works.filter(
      (work) =>
        work.group !== "done" &&
        !isUndated(placed(work)) &&
        (everyRow || hasRow(work) || held.has(work.issue.id)),
    );
    const open = own.length > 0 && !folded.has(id);
    const heading: EpicRow = { kind: "epic", id, epic, works, parent: own.length > 0, open };
    return open ? [heading, ...inOrder(own).map(rowOf)] : [heading];
  });

  const all = groups.flatMap(({ works }) => works);
  const undated = inOrder(all.filter((work) => isUndated(placed(work)))).map(rowOf);
  if (undated.length === 0) return epics;
  // Nothing has a date yet, so that is what there is to do.
  const first = undated.length === all.length;
  const intro: Row[] = first ? [{ kind: "intro", id: "intro" }] : [];
  if (first && epics.length === 0) return [...intro, ...undated];
  const open = undatedOpen ?? first;
  const count = undated.filter(({ span }) => span === null).length;
  return [
    ...intro,
    ...epics,
    { kind: "undated", id: "undated", count, open },
    ...(open ? undated : []),
  ];
}

/** The numbers of one day, week or month. */
export interface Cell extends Period {
  done: Work[];
  planned: Work[];
}

/** The numbers in the lane of an epic, the earliest first. */
export function cellsOf(works: Work[], zoom: Zoom, weekStartsOn: number): Cell[] {
  const places = new Map<number, Period>();
  const numbers = workNumbers(works, (day) => {
    const place = placeAt(zoom, dayNumber(day), weekStartsOn);
    places.set(place.start, place);
    return place.start;
  });
  return [...numbers]
    .map(([start, own]) => ({ ...(places.get(start) as Period), ...own }))
    .sort((a, b) => a.start - b.start);
}

/** From the first to the last day that has something to show, for rangeOf. */
export function daysOf(groups: EpicWork[]): Span[] {
  let first: string | null = null;
  let last: string | null = null;
  const reach = (day: string | null | undefined) => {
    if (!day) return;
    if (first === null || day < first) first = day;
    if (last === null || day > last) last = day;
  };
  for (const { epic, works } of groups) {
    reach(epic?.due_date);
    for (const { day, group, span } of works) {
      reach(day);
      if (group === "done") continue;
      reach(span?.[0]);
      reach(span?.[1]);
    }
  }
  return first && last ? [[dayNumber(first), dayNumber(last)]] : [];
}

/** Where a bar is after moving it, or one of its ends. The ends never cross. */
export function shiftSpan([start, end]: Span, mode: Mode, by: number): Span {
  if (mode === "move") return [start + by, end + by];
  return mode === "start" ? [Math.min(start + by, end), end] : [start, Math.max(end + by, start)];
}

/** The dates for a span. */
export const datesOf = ([start, end]: Span) => ({
  start_date: dayText(start),
  due_date: dayText(end),
});

/** The issues that block others, with what they block, while both have a row. */
export function blockingPairs(
  links: ProjectLink[] | undefined,
  rows: ReadonlyMap<string, unknown>,
) {
  return (links ?? []).filter(
    (link) => link.kind === "blocks" && rows.has(link.source_id) && rows.has(link.target_id),
  );
}
