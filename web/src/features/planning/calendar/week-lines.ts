import { lateBefore, longWork, type Work, workByDay } from "../work";
import { dayAfter } from "./period";

// The days as lines that open in place. This says which lines there are and where the keys lead, and
// WorkLines draws them.

/** A day, or one of the two lines around the days. */
export interface Section {
  /** The day itself, "earlier" for what is late since before, or "long" for work over a week. */
  id: string;
  /** Null for the lines that are no day. */
  day: string | null;
  open: Work[];
  done: Work[];
}

/**
 * The days with their work. With `today` among them, what is late since before the first one has a
 * line above, because it would stand nowhere else. Give no `today` where it is not wanted.
 */
export function sectionsOf(works: Work[], days: string[], today?: string): Section[] {
  const [first = "", last = ""] = [days[0], days.at(-1)];
  const byDay = workByDay(works);
  const section = (id: string, day: string | null, own: Work[]): Section => ({
    id,
    day,
    open: own.filter(({ group }) => group !== "done"),
    done: own.filter(({ group }) => group === "done"),
  });
  const earlier = today && today >= first && today <= last ? lateBefore(works, first) : [];
  const long = longWork(works, first, last);
  return [
    ...(earlier.length > 0 ? [section("earlier", null, earlier)] : []),
    ...days.map((day) => section(day, day, byDay.get(day) ?? [])),
    ...(long.length > 0 ? [section("long", null, long)] : []),
  ];
}

export const sectionWork = ({ open, done }: Section): Work[] => [...open, ...done];

interface Base {
  id: string;
  section: Section;
}

export type Line =
  /** A day itself. `finished` says that its finished issues are in view. */
  | (Base & { kind: "head"; open: boolean; finished: boolean })
  | (Base & { kind: "issue"; work: Work })
  /** All finished work of a day in one line. */
  | (Base & { kind: "done"; open: boolean })
  /** Makes an issue on the day, where there is no pointer that could rest on it. */
  | (Base & { kind: "create" });

export const issueLine = (issue: { id: string }) => `issue:${issue.id}`;
export const doneLine = (section: string) => `done:${section}`;

/**
 * Every line that is shown, from top to bottom. What people opened or closed is in `opened`, and
 * `first` says which sections are open before that. Finished work is folded in a line of its own, but
 * not where a day before today has nothing else.
 */
export function linesOf(
  sections: Section[],
  opened: ReadonlyMap<string, boolean>,
  {
    first,
    today,
    create = false,
  }: { first: (section: Section) => boolean; today: string; create?: boolean },
): Line[] {
  return sections.flatMap((section): Line[] => {
    const { id, day, open: works, done } = section;
    const some = works.length + done.length > 0;
    const open = some && (opened.get(id) ?? first(section));
    const doneId = doneLine(id);
    const alone = works.length === 0 && id !== today;
    const finished = open && done.length > 0 && (alone || opened.get(doneId) === true);
    const head: Line = { kind: "head", id, section, open, finished };
    if (!open) return [head];
    const row = (work: Work): Line => ({ kind: "issue", id: issueLine(work.issue), section, work });
    return [
      head,
      ...works.map(row),
      ...(done.length > 0 && !alone
        ? [{ kind: "done", id: doneId, section, open: finished } satisfies Line]
        : []),
      ...(finished ? done.map(row) : []),
      ...(create && day ? [{ kind: "create", id: `new:${id}`, section } satisfies Line] : []),
    ];
  });
}

/** What a key does: go to a line, go to a day that may be in another week, or open and close. */
export type Step = { to: string } | { day: string } | { set: string; open: boolean };

export function stepFrom(lines: Line[], id: string, key: string): Step | null {
  const index = lines.findIndex((line) => line.id === id);
  const line = lines[index];
  const days = lines.flatMap(({ kind, section }) =>
    kind === "head" && section.day ? [section.day] : [],
  );
  const [first, last] = [days[0], days.at(-1)];
  if (!line || !first || !last) return null;
  const { section } = line;
  switch (key) {
    case "ArrowDown":
    case "ArrowUp": {
      const by = key === "ArrowDown" ? 1 : -1;
      const next = lines[index + by];
      return next ? { to: next.id } : { day: dayAfter(by > 0 ? last : first, by) };
    }
    case "Home":
      return { to: first };
    case "End":
      return { to: last };
    case "PageUp":
    case "PageDown":
      return { day: dayAfter(section.day ?? first, key === "PageUp" ? -7 : 7) };
    case "ArrowRight": {
      if (line.kind !== "head" && line.kind !== "done") return null;
      if (!line.open) {
        return sectionWork(section).length > 0 ? { set: line.id, open: true } : null;
      }
      const next = lines[index + 1];
      return next?.section === section ? { to: next.id } : null;
    }
    case "ArrowLeft": {
      if ((line.kind === "head" || line.kind === "done") && line.open) {
        return { set: line.id, open: false };
      }
      if (line.kind === "head") return null;
      const folded = lines.find((other) => other.id === doneLine(section.id));
      const finished = line.kind === "issue" && line.work.group === "done";
      return { to: finished && folded ? folded.id : section.id };
    }
    default:
      return null;
  }
}

/** How much of some work is below each epic, the most first and what is below none at the end. */
export function epicNumbers(
  works: Work[],
  epicOf: (issue: Work["issue"]) => string | null,
): [epic: string | null, count: number][] {
  const counts = new Map<string | null, number>();
  for (const { issue } of works) {
    const epic = epicOf(issue);
    counts.set(epic, (counts.get(epic) ?? 0) + 1);
  }
  return [...counts].sort((a, b) => Number(a[0] === null) - Number(b[0] === null) || b[1] - a[1]);
}
