import { addDays } from "date-fns";
import type { Issue } from "@/api/types";
import { parseDay, toDay } from "@/lib/format";
import type { DateChange } from "./dates-dialog";
import { groupBy } from "./group";

export interface Row {
  issue: Issue;
  depth: number;
}

export const isDated = (issue: Issue) => issue.start_date !== null || issue.due_date !== null;

const firstDay = (issue: Issue) => issue.start_date ?? issue.due_date ?? "9999";

/**
 * Children come right after their parent, each level by start date. An issue is shown when it
 * has a date, when something below it does, or when undated issues were asked for.
 */
export function timelineRows(issues: Issue[], undated: boolean): Row[] {
  const ids = new Set(issues.map((issue) => issue.id));
  const children = groupBy(issues, (issue) =>
    issue.parent_id && ids.has(issue.parent_id) ? issue.parent_id : "",
  );
  const walk = (parent: string, depth: number): Row[] =>
    [...(children.get(parent) ?? [])]
      .sort((a, b) => firstDay(a).localeCompare(firstDay(b)))
      .flatMap((issue) => {
        const below = walk(issue.id, depth + 1);
        return undated || isDated(issue) || below.length > 0 ? [{ issue, depth }, ...below] : [];
      });
  return walk("", 0);
}

const shiftDay = (day: string, by: number) => toDay(addDays(parseDay(day), by));

/** What a drag or key press changes: the whole bar, or one of its ends. */
export type Mode = "move" | "start" | "end";

/** New dates after moving the whole bar or one of its ends. Ends never cross. */
export function shifted(issue: Issue, mode: Mode, by: number): DateChange {
  const start = issue.start_date ?? (issue.due_date as string);
  const end = issue.due_date ?? (issue.start_date as string);
  if (mode === "move") {
    return {
      id: issue.id,
      ...(issue.start_date && { start_date: shiftDay(issue.start_date, by) }),
      ...(issue.due_date && { due_date: shiftDay(issue.due_date, by) }),
    };
  }
  const moved = shiftDay(mode === "start" ? start : end, by);
  // YYYY-MM-DD sorts like the days it names.
  return mode === "start"
    ? { id: issue.id, start_date: [moved, end].sort()[0], due_date: end }
    : { id: issue.id, start_date: start, due_date: [moved, start].sort()[1] };
}
