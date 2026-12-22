import { getLocale } from "@/i18n";
import { persisted } from "@/lib/persisted";

// A place on the timeline is a number of days, so that a pixel is one multiplication away and no
// time zone or change of the clock can shift a bar.

const dayLength = 86_400_000;

/** The number of a day, counted from 1970. */
export const dayNumber = (day: string) => Math.round(Date.parse(`${day}T00:00:00Z`) / dayLength);

const dateOf = (day: number) => new Date(day * dayLength);

/** YYYY-MM-DD */
export const dayText = (day: number) => dateOf(day).toISOString().slice(0, 10);

/** First and last day, both included. */
export type Span = readonly [start: number, end: number];

// Zoom

/** Pixels per day of each step. */
export const zooms = { weeks: 40, months: 14, quarters: 5 } as const;
export type Zoom = keyof typeof zooms;
export const zoomSteps = Object.keys(zooms) as Zoom[];

const narrowest = 3;
const widest = 64;

const stored = persisted<number>("timeline-day-width", zooms.months);

export const fitDayWidth = (width: number) =>
  Number.isFinite(width) ? Math.min(widest, Math.max(narrowest, width)) : zooms.months;

export const dayWidthStore = {
  use: () => fitDayWidth(stored.use()),
  set: (width: number) => stored.set(Math.round(fitDayWidth(width) * 100) / 100),
};

/** What the scale shows at this width. Between the steps it stays readable. */
export function zoomAt(dayWidth: number): Zoom {
  if (dayWidth >= 26) return "weeks";
  return dayWidth >= 8.5 ? "months" : "quarters";
}

/** How long an issue is that gets its dates by one click. */
export const clickLength: Record<Zoom, number> = { weeks: 3, months: 7, quarters: 14 };

// Range

const yearStart = (year: number) => Date.UTC(year, 0, 1) / dayLength;
/** A year typed wrong must not make the timeline longer than a browser can draw. */
const farthest = 20;

/**
 * The days that can be scrolled to: a year more on both sides than there is to see. It begins and
 * ends with a year, so that it seldom changes while bars move.
 */
export function rangeOf(today: number, spans: Iterable<Span>): Span {
  let first = today;
  let last = today;
  for (const [start, end] of spans) {
    first = Math.min(first, start);
    last = Math.max(last, end);
  }
  const now = dateOf(today).getUTCFullYear();
  const from = Math.max(dateOf(first).getUTCFullYear() - 1, now - farthest);
  const to = Math.min(dateOf(last).getUTCFullYear() + 2, now + farthest);
  return [yearStart(from), yearStart(to) - 1];
}

// Periods

type Unit = "day" | "week" | "month" | "quarter";

const unitsOf: Record<Zoom, { upper: Unit; lower: Unit }> = {
  weeks: { upper: "month", lower: "day" },
  months: { upper: "month", lower: "week" },
  quarters: { upper: "quarter", lower: "month" },
};

/** What the arrows go by. */
export const stepOf: Record<Zoom, Unit> = { weeks: "week", months: "month", quarters: "quarter" };

/** The first day of the period a day is in, or of the one some periods later. */
export function periodStart(day: number, unit: Unit, weekStartsOn: number, later = 0): number {
  if (unit === "day") return day + later;
  const date = dateOf(day);
  if (unit === "week") return day - ((date.getUTCDay() - weekStartsOn + 7) % 7) + later * 7;
  const months = unit === "month" ? 1 : 3;
  const month = Math.floor(date.getUTCMonth() / months) * months + later * months;
  return Date.UTC(date.getUTCFullYear(), month, 1) / dayLength;
}

export interface Period {
  start: number;
  /** The first day after it. */
  end: number;
}

function periods([first, last]: Span, unit: Unit, weekStartsOn: number): Period[] {
  const result: Period[] = [];
  let start = periodStart(first, unit, weekStartsOn);
  while (start <= last) {
    const end = periodStart(start, unit, weekStartsOn, 1);
    result.push({ start, end });
    start = end;
  }
  return result;
}

/** The two lines of the scale for the days in view. */
export function ticks(zoom: Zoom, view: Span, weekStartsOn: number) {
  const { upper, lower } = unitsOf[zoom];
  return {
    upper: periods(view, upper, weekStartsOn),
    lower: periods(view, lower, weekStartsOn),
  };
}

/** Saturday or Sunday. */
export const isWeekend = (day: number) => dateOf(day).getUTCDay() % 6 === 0;

// Texts

const formats = new Map<string, Intl.DateTimeFormat>();

/** Making a format takes much longer than using it. */
function format(options: Intl.DateTimeFormatOptions): Intl.DateTimeFormat {
  const key = `${getLocale()} ${JSON.stringify(options)}`;
  let found = formats.get(key);
  if (!found) {
    found = new Intl.DateTimeFormat(getLocale(), { timeZone: "UTC", ...options });
    formats.set(key, found);
  }
  return found;
}

export const dayOfMonth = (day: number) => dateOf(day).getUTCDate();
export const weekday = (day: number) => format({ weekday: "narrow" }).format(dateOf(day));
export const monthName = (day: number) => format({ month: "short" }).format(dateOf(day));
export const dayAndMonth = (day: number) =>
  format({ day: "numeric", month: "short" }).format(dateOf(day));
export const monthAndYear = (day: number) =>
  format({ month: "long", year: "numeric" }).format(dateOf(day));

export function quarterOf(day: number) {
  const date = dateOf(day);
  return { quarter: Math.floor(date.getUTCMonth() / 3) + 1, year: String(date.getUTCFullYear()) };
}

/** "12 – 18 Dec", with the year when it is not this one. */
export function spanText([start, end]: Span, today: number): string {
  const year = dateOf(today).getUTCFullYear();
  const known = [start, end].every((day) => dateOf(day).getUTCFullYear() === year);
  return format({
    day: "numeric",
    month: "short",
    year: known ? undefined : "numeric",
  }).formatRange(dateOf(start), dateOf(end));
}
