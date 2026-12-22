import {
  addDays,
  addMonths,
  differenceInCalendarDays,
  endOfMonth,
  endOfWeek,
  startOfMonth,
  startOfWeek,
} from "date-fns";
import { getLocale } from "@/i18n";
import { parseDay, toDay } from "@/lib/format";

export type View = "month" | "week";

export const dayAfter = (day: string, by: number) => toDay(addDays(parseDay(day), by));

/** The day at the same place in another month or week. */
export function turned(day: string, view: View, by: number): string {
  return view === "month" ? toDay(addMonths(parseDay(day), by)) : dayAfter(day, by * 7);
}

/** The weeks on screen, each with its seven days. */
export function weeksOf(day: string, view: View, weekStartsOn: 0 | 1 | 6): string[][] {
  const date = parseDay(day);
  const first = startOfWeek(view === "month" ? startOfMonth(date) : date, { weekStartsOn });
  const last = endOfWeek(view === "month" ? endOfMonth(date) : date, { weekStartsOn });
  const count = (differenceInCalendarDays(last, first) + 1) / 7;
  return Array.from({ length: count }, (_, week) =>
    Array.from({ length: 7 }, (_, column) => toDay(addDays(first, week * 7 + column))),
  );
}

/** "December 2026", or "December 2026 – January 2027" for a week in both. The year steps back. */
export function PeriodTitle({ from, to, short }: { from: string; to: string; short?: boolean }) {
  const format = new Intl.DateTimeFormat(getLocale(), {
    month: short ? "short" : "long",
    year: "numeric",
  });
  return format.formatRangeToParts(parseDay(from), parseDay(to)).map((part, index) => (
    // biome-ignore lint/suspicious/noArrayIndexKey: the parts of a text have no other name
    <span key={index} className={part.type === "month" ? "font-semibold" : "text-muted-foreground"}>
      {part.value}
    </span>
  ));
}

/** The button that holds the title and opens a small month. */
export const periodButtonClass =
  "max-w-[calc(100%+9px)] gap-1.5 px-2 text-xl leading-8 [--pull:9px]";
