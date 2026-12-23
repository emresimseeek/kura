import { differenceInCalendarDays } from "date-fns";
import { compareRank } from "@/api/issue-cache";
import type { Issue, StatusCategory } from "@/api/types";
import { parseDay } from "@/lib/format";
import { daySpan } from "./calendar-model";

// Where an issue stands in time, for the calendar and the timeline. Both say the same about it,
// because both ask here. Days are YYYY-MM-DD in the time zone of the person, and sort as they are.

/** What an issue is to whoever looks at the days, the most urgent first. */
export const workGroups = ["waiting", "running", "late", "planned", "done"] as const;
export type WorkGroup = (typeof workGroups)[number];

/** Work of more days than this goes on beside the days, not on one of them. */
export const mostDays = 7;

export interface Work {
  issue: Issue;
  /** The first group that holds, so that every issue is counted once. */
  group: WorkGroup;
  /** The one day it stands on. Null for long work and without a date. */
  day: string | null;
  /** The first and the last day that it was planned for. */
  span: [string, string] | null;
  /** Open work over more than a week, which nobody waits for and no agent has at the moment. */
  long: boolean;
  /** Since when it waits, or an agent works on it. Null when nobody knows. */
  since: number | null;
  /** It is open after its due date, also while it waits or goes on. */
  overdue: boolean;
}

export interface WorkContext {
  today: string;
  /** The day of a time where the person is, see dayReader. */
  dayOf: (timestamp: number) => string;
  category: (issue: Issue) => StatusCategory | undefined;
}

/** How many days it takes, the first and the last one included. */
export const daysIn = ([first, last]: [string, string]): number =>
  differenceInCalendarDays(parseDay(last), parseDay(first)) + 1;

/** An agent has it, but does nothing: it was stopped, or has not begun. */
const idle = (issue: Issue) => issue.agent_state === "stopped" || issue.agent_state === "queued";

export function workOf(issue: Issue, { today, dayOf, category }: WorkContext): Work {
  const span = daySpan(issue);
  const own = category(issue);
  // Between a click and the answer the status is known and the time is not.
  if (issue.resolved_at !== null || own === "done") {
    const day = issue.resolved_at === null ? today : dayOf(issue.resolved_at);
    return { issue, group: "done", day, span, long: false, since: null, overdue: false };
  }
  const overdue = issue.due_date !== null && issue.due_date < today;
  const at = { issue, span, overdue, long: false };
  if (issue.waits_for !== null) {
    return { ...at, group: "waiting", day: today, since: issue.waits_since };
  }
  if (issue.run_started_at !== null) {
    return { ...at, group: "running", day: today, since: issue.run_started_at };
  }
  if (overdue) return { ...at, group: "late", day: issue.due_date, since: null };
  // Only a status says so, and that can be forgotten. So it does not outweigh a day that has passed.
  const running = own === "in_progress" && !idle(issue);
  const group = running ? "running" : "planned";
  if (span && daysIn(span) > mostDays) return { ...at, group, day: null, long: true, since: null };
  if (running) return { ...at, group, day: today, since: null };
  // With a start date alone nothing is late, so it is still to come today.
  const day = issue.due_date ?? issue.start_date;
  return { ...at, group, day: day && day < today ? today : day, since: null };
}

/** Unknown times come last. The difference of two of them is not a number, and counts as equal. */
const byTime = (a: number | null, b: number | null) =>
  (a ?? Number.POSITIVE_INFINITY) - (b ?? Number.POSITIVE_INFINITY) || 0;

/**
 * The order in which work is shown: by group, then what waits for the person who looks, what has
 * waited or run the longest, the oldest due date, and at last the order of the project. Of finished
 * work the latest comes first.
 */
export function compareWork(a: Work, b: Work): number {
  const groups = workGroups.indexOf(a.group) - workGroups.indexOf(b.group);
  if (groups !== 0) return groups;
  if (a.group === "done") {
    return byTime(b.issue.resolved_at, a.issue.resolved_at) || compareRank(a.issue, b.issue);
  }
  return (
    Number(b.issue.waits_for_you) - Number(a.issue.waits_for_you) ||
    byTime(a.since, b.since) ||
    (a.issue.due_date ?? "~").localeCompare(b.issue.due_date ?? "~") ||
    compareRank(a.issue, b.issue)
  );
}

export type WorkCounts = Record<WorkGroup, number>;

export function countWork(works: Work[]): WorkCounts {
  const counts: WorkCounts = { waiting: 0, running: 0, late: 0, planned: 0, done: 0 };
  for (const { group } of works) counts[group] += 1;
  return counts;
}

function collect<Key>(works: Work[], key: (work: Work) => Key | null): Map<Key, Work[]> {
  const found = new Map<Key, Work[]>();
  for (const work of works) {
    const at = key(work);
    if (at === null) continue;
    const others = found.get(at);
    if (others) others.push(work);
    else found.set(at, [work]);
  }
  return found;
}

/** The work of each day that has any, in the order of compareWork. Long work is on none of them. */
export const workByDay = (works: Work[]): Map<string, Work[]> =>
  collect(works.toSorted(compareWork), ({ day }) => day);

/** The work over more than a week that touches these days, in the order of compareWork. */
export const longWork = (works: Work[], first: string, last: string): Work[] =>
  works
    .filter(({ long, span }) => long && span && span[0] <= last && span[1] >= first)
    .sort(compareWork);

/** What is late from days before the first one on screen, so that nobody forgets it. */
export const lateBefore = (works: Work[], first: string): Work[] =>
  works
    .filter(({ group, day }) => group === "late" && day !== null && day < first)
    .sort(compareWork);

/** Open work that stands nowhere, because it has no date and nobody works on it. */
export const undatedWork = (works: Work[]): Work[] =>
  works.filter(({ day, long }) => day === null && !long);

/** On the timeline it has a row and a bar. All other work is a number. */
export const hasRow = ({ group, long }: Work): boolean =>
  long || group === "waiting" || group === "running" || group === "late";

/** The numbers of one place on the timeline, with the work behind them. */
export interface WorkNumbers {
  done: Work[];
  planned: Work[];
}

/**
 * The work without a row by day, or by whatever longer time a day is in. The present one can have
 * both numbers.
 */
export function workNumbers<Key>(works: Work[], at: (day: string) => Key): Map<Key, WorkNumbers> {
  const numbers = new Map<Key, WorkNumbers>();
  const shown = works.filter((work) => !hasRow(work)).sort(compareWork);
  for (const [key, own] of collect(shown, ({ day }) => (day === null ? null : at(day)))) {
    numbers.set(key, {
      done: own.filter(({ group }) => group === "done"),
      planned: own.filter(({ group }) => group === "planned"),
    });
  }
  return numbers;
}

/**
 * Finds the epic of an issue. What is loaded is newer than what the server said about the epic, for
 * example when a parent has just moved. A filter can leave the parents out, and then that counts.
 */
export function epicFinder(loaded: Issue[], epics: Issue[]): (issue: Issue) => string | null {
  const byId = new Map([...loaded, ...epics].map((issue) => [issue.id, issue]));
  const ids = new Set(epics.map(({ id }) => id));
  return (issue) => {
    let at = issue;
    // Two moves at once can make a circle here for a moment.
    for (let steps = 0; steps < byId.size + 1; steps++) {
      if (at.parent_id === null) return null;
      if (ids.has(at.parent_id)) return at.parent_id;
      const parent = byId.get(at.parent_id);
      if (!parent) return at.epic_id;
      at = parent;
    }
    return null;
  };
}

export interface EpicWork {
  /** Null for what is below none. */
  epic: Issue | null;
  /** In the order of compareWork. The epic itself is not in it. */
  works: Work[];
}

/** Every epic in the order of the project, also without work, and what is below none at the end. */
export function workByEpic(works: Work[], epics: Issue[]): EpicWork[] {
  const epicOf = epicFinder(
    works.map(({ issue }) => issue),
    epics,
  );
  const known = new Set(epics.map(({ id }) => id));
  const below = collect(
    works.filter(({ issue }) => !known.has(issue.id)).sort(compareWork),
    // The epic can be one that this person got no answer about yet.
    ({ issue }) => epicOf(issue) ?? "",
  );
  const rows: EpicWork[] = epics
    .toSorted(compareRank)
    .map((epic) => ({ epic, works: below.get(epic.id) ?? [] }));
  const others = [...below].flatMap(([id, own]) => (known.has(id) ? [] : own)).sort(compareWork);
  return others.length > 0 ? [...rows, { epic: null, works: others }] : rows;
}
