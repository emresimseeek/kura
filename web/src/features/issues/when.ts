import { addDays, differenceInCalendarDays } from "date-fns";
import type { IssueInput } from "@/api/types";
import { t } from "@/i18n";
import { formatDay, parseDay, toDay } from "@/lib/format";

/** The first and the last day of an issue as YYYY-MM-DD. Both days count. */
export interface When {
  start: string | null;
  due: string | null;
}

export const noDates: When = { start: null, due: null };

/** Ten years. Longer ones are typing errors. */
export const maxDays = 3650;

const shift = (day: string, days: number) => toDay(addDays(parseDay(day), days));

/** How many days it takes: 1 when it starts and ends on the same day. Null without both dates. */
export function daysOf({ start, due }: When): number | null {
  if (!start || !due) return null;
  const days = differenceInCalendarDays(parseDay(due), parseDay(start)) + 1;
  return days > 0 ? days : null;
}

/** The due date follows from the start, or the start from the due date when only that is known. */
export function withDays({ start, due }: When, days: number, today: string): When {
  const first = start ?? (due ? shift(due, 1 - days) : today);
  return { start: first, due: shift(first, days - 1) };
}

/**
 * Another start leaves the due date where it is. It moves along when it would be before the start,
 * and when a duration was asked for, which stays then.
 */
export function withStart(when: When, start: string | null, keepDays = false): When {
  const { due } = when;
  if (!start || !due || (due >= start && !keepDays)) return { start, due };
  return withDays({ start, due: null }, daysOf(when) ?? 1, start);
}

/** Another due date leaves the start where it is, unless the start would be after it. */
export function withDue(when: When, due: string | null): When {
  const { start } = when;
  if (!start || !due || due >= start) return { start, due };
  return withDays({ start: null, due }, daysOf(when) ?? 1, due);
}

export const isSameWhen = (a: When, b: When) => a.start === b.start && a.due === b.due;

export const whenOf = (issue: { start_date?: string | null; due_date?: string | null }): When => ({
  start: issue.start_date || null,
  due: issue.due_date || null,
});

/** What to send. Only what differs, and "" for a date that was taken away. */
export function whenChange(before: When, next: When): Pick<IssueInput, "start_date" | "due_date"> {
  return {
    ...(next.start !== before.start && { start_date: next.start ?? "" }),
    ...(next.due !== before.due && { due_date: next.due ?? "" }),
  };
}

/** "3 days", "2 weeks". */
export function daysText(days: number): string {
  return days % 7 === 0
    ? t("issues.when.weeks", { count: days / 7 })
    : t("issues.when.days", { count: days });
}

/** "3 Mar – 9 Mar", or the one date there is. */
export function whenText({ start, due }: When): string {
  const days = start === due ? [start] : [start, due];
  return days
    .filter((day) => day !== null)
    .map(formatDay)
    .join(" – ");
}
