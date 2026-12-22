import { addDays } from "date-fns";
import type { Issue } from "@/api/types";
import { parseDay, toDay } from "@/lib/format";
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
