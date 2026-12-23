import { getLocale, t } from "@/i18n";
import { persisted } from "@/lib/persisted";

// A place on the timeline is a number of days, so that no time zone or change of the clock can shift
// a bar. Today can be wider than the other days, so only a TimeScale turns days into pixels and back.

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
export const zooms = { days: 45, weeks: 14, months: 3 } as const;
export type Zoom = keyof typeof zooms;
export const zoomSteps = Object.keys(zooms) as Zoom[];

const narrowest = 2;
const widest = 64;

const stored = persisted<number>("timeline-day-width", zooms.days);

export const fitDayWidth = (width: number) =>
  Number.isFinite(width) ? Math.min(widest, Math.max(narrowest, width)) : zooms.days;

export const dayWidthStore = {
  use: () => fitDayWidth(stored.use()),
  set: (width: number) => stored.set(Math.round(fitDayWidth(width) * 100) / 100),
};

/** What the scale shows at this width. Between the steps it stays readable. */
export function zoomAt(dayWidth: number): Zoom {
  if (dayWidth >= 36) return "days";
  return dayWidth >= 9 ? "weeks" : "months";
}

/** How long an issue is that gets its dates by one click. */
export const clickLength: Record<Zoom, number> = { days: 3, weeks: 7, months: 14 };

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

/** The lower one is a place: a number stands for all of its days. */
const unitsOf: Record<Zoom, { upper: Unit; lower: Unit }> = {
  days: { upper: "month", lower: "day" },
  weeks: { upper: "month", lower: "week" },
  months: { upper: "quarter", lower: "month" },
};

/** What the arrows go by. */
export const stepOf: Record<Zoom, Unit> = { days: "week", weeks: "month", months: "quarter" };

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

/** The day, week or month that a day is in, whatever the scale counts by. */
export function placeAt(zoom: Zoom, day: number, weekStartsOn: number): Period {
  const { lower } = unitsOf[zoom];
  const start = periodStart(day, lower, weekStartsOn);
  return { start, end: periodStart(start, lower, weekStartsOn, 1) };
}

/** The two lines of the scale for the days in view. */
export function ticks(zoom: Zoom, view: Span, weekStartsOn: number) {
  const { upper, lower } = unitsOf[zoom];
  return {
    upper: periods(view, upper, weekStartsOn),
    lower: periods(view, lower, weekStartsOn),
  };
}

// Pixels

export interface TimeScale {
  zoom: Zoom;
  /** The first and the last day that can be scrolled to. */
  from: number;
  to: number;
  today: number;
  /** Pixels per day, for all days but today. */
  dayWidth: number;
  /** Pixels from the first day to the start of a day. A fraction is a time of that day. */
  placeOf: (day: number) => number;
  /** The day at a pixel, with the part of it that has passed there. */
  dayAt: (pixel: number) => number;
  /** Of all days together. */
  width: number;
}

/** Today has a width of its own while the scale counts by days. */
export function timeScale(
  [from, to]: Span,
  today: number,
  dayWidth: number,
  todayWidth: number,
): TimeScale {
  const zoom = zoomAt(dayWidth);
  const wide = zoom === "days" ? todayWidth : dayWidth;
  const start = (today - from) * dayWidth;
  const placeOf = (day: number) => {
    if (day <= today) return (day - from) * dayWidth;
    if (day < today + 1) return start + (day - today) * wide;
    return (day - from - 1) * dayWidth + wide;
  };
  const dayAt = (pixel: number) => {
    if (pixel <= start) return from + pixel / dayWidth;
    if (pixel < start + wide) return today + (pixel - start) / wide;
    return today + 1 + (pixel - start - wide) / dayWidth;
  };
  return { zoom, from, to, today, dayWidth, placeOf, dayAt, width: placeOf(to + 1) };
}

/**
 * The day at the left end when the timeline opens: the start of the week, but never today itself,
 * because what was finished yesterday matters too. Where there is little room it goes on until
 * today stands well inside. Weeks and months begin with the one before.
 */
export function openingDay(scale: TimeScale, room: number, weekStartsOn: number): number {
  const { zoom, today, placeOf } = scale;
  if (zoom !== "days") {
    const { start, end } = placeAt(zoom, today, weekStartsOn);
    const before = placeAt(zoom, start - 1, weekStartsOn).start;
    return placeOf(end) - placeOf(before) <= room ? before : start;
  }
  let day = Math.min(periodStart(today, "week", weekStartsOn), today - 1);
  while (day < today - 1 && placeOf(today + 1) - placeOf(day) > room * 0.6) day++;
  return day;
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

/** The name of a day, week or month: "23 Dec", "Week from 21 Dec", "December 2026". */
export function placeText({ start }: Period, zoom: Zoom, today: number): string {
  if (zoom === "months") return monthAndYear(start);
  const day = spanText([start, start], today);
  return zoom === "days" ? day : t("planning.timeline.weekFrom", { day });
}
