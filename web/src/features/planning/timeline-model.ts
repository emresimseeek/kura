import { addDays, differenceInCalendarDays } from "date-fns";
import type { KeyboardEvent } from "react";
import type { Issue } from "@/api/types";
import { parseDay, toDay } from "@/lib/format";
import { daySpan } from "./calendar-model";
import type { DateChange } from "./dates-dialog";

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

const steps: Record<string, number> = { ArrowLeft: -1, ArrowRight: 1, ArrowUp: -7, ArrowDown: 7 };

/** What a key does to the dates of an issue, as planning.dates.keys says it. Null for all others. */
export function dateStep(
  event: Pick<KeyboardEvent, "key" | "shiftKey" | "altKey" | "ctrlKey" | "metaKey">,
): { mode: Mode; by: number } | null {
  const by = steps[event.key];
  if (!event.shiftKey || event.metaKey || by === undefined) return null;
  return { mode: event.altKey ? "end" : event.ctrlKey ? "start" : "move", by };
}

/**
 * The dates of an issue that was put on the line of a day: it is due then and takes as long as
 * before. Without dates it gets this one day. Null when nothing would change.
 */
export function dueOn(issue: Issue, day: string): DateChange | null {
  const span = daySpan(issue);
  if (!span) return { id: issue.id, start_date: day, due_date: day };
  const by = differenceInCalendarDays(parseDay(day), parseDay(span[1]));
  return by === 0 ? null : shifted(issue, "move", by);
}
