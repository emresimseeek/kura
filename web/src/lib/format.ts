import { getLocale } from "@/i18n";

/** Calendar dates have no time zone, so they are read as local midnight and never shift a day. */
export function parseDay(day: string): Date {
  const [year = 0, month = 1, date = 1] = day.split("-").map(Number);
  return new Date(year, month - 1, date);
}

/** YYYY-MM-DD in local time. */
export function toDay(date: Date): string {
  const pad = (value: number) => String(value).padStart(2, "0");
  return `${date.getFullYear()}-${pad(date.getMonth() + 1)}-${pad(date.getDate())}`;
}

/** "2026-03-02T18:00" in local time, as a field for a time wants it. */
export function toFieldTime(time: number): string {
  const date = new Date(time);
  return `${toDay(date)}T${date.toTimeString().slice(0, 5)}`;
}

/**
 * Gives the day of a time as YYYY-MM-DD in an IANA time zone. For many times ask once and keep the
 * function, because making a format takes much longer than using it.
 */
export function dayReader(timeZone: string): (timestamp: number) => string {
  try {
    const format = new Intl.DateTimeFormat("en", {
      timeZone,
      year: "numeric",
      month: "2-digit",
      day: "2-digit",
    });
    return (timestamp) => {
      const parts = Object.fromEntries(
        format.formatToParts(timestamp).map((part) => [part.type, part.value]),
      );
      return `${parts.year}-${parts.month}-${parts.day}`;
    };
  } catch {
    // The server can know a zone that this browser does not.
    return (timestamp) => toDay(new Date(timestamp));
  }
}

/** Today as YYYY-MM-DD in an IANA time zone. */
export const today = (timeZone: string): string => dayReader(timeZone)(Date.now());

/**
 * A calendar date such as "12 Mar", with the year when it is not this year. Below a heading that
 * names a year, give that one.
 */
export function formatDay(day: string, knownYear = new Date().getFullYear()): string {
  const date = parseDay(day);
  const sameYear = date.getFullYear() === knownYear;
  return date.toLocaleDateString(getLocale(), {
    day: "numeric",
    month: "short",
    year: sameYear ? undefined : "numeric",
  });
}

export function formatDateTime(timestamp: number): string {
  return new Date(timestamp).toLocaleString(getLocale(), {
    dateStyle: "medium",
    timeStyle: "short",
  });
}

/**
 * Formats a date and time in an IANA time zone, naming the zone when it differs from the reader's
 * browser zone. Falls back to the browser zone if the zone is missing or unknown to this browser.
 */
export function formatDateTimeInZone(timestamp: number, timeZone?: string | null): string {
  if (!timeZone) return formatDateTime(timestamp);
  const locale = getLocale();
  try {
    const format = new Intl.DateTimeFormat(locale, {
      dateStyle: "medium",
      timeStyle: "short",
      timeZone,
    });
    const text = format.format(timestamp);
    const browserZone = new Intl.DateTimeFormat(locale).resolvedOptions().timeZone;
    const targetZone = format.resolvedOptions().timeZone;
    return targetZone !== browserZone ? `${text} (${timeZone})` : text;
  } catch {
    // The server can know a zone that this browser does not.
    return formatDateTime(timestamp);
  }
}

/** The day too, unless it is today, and the year unless it is this one. */
function clockOptions(timestamp: number, now: number): Intl.DateTimeFormatOptions {
  const [date, today] = [new Date(timestamp), new Date(now)];
  // As formatDateTime writes it: "2:20 PM", but "02:20" where the day has 24 hours.
  const { hour12 } = new Intl.DateTimeFormat(getLocale(), { hour: "numeric" }).resolvedOptions();
  const clock = { hour: hour12 ? "numeric" : "2-digit", minute: "2-digit" } as const;
  if (date.toDateString() === today.toDateString()) return clock;
  const year = date.getFullYear() === today.getFullYear() ? undefined : "numeric";
  return { day: "numeric", month: "short", year, ...clock };
}

/** "14:20" for today, otherwise "3 Mar, 14:20". */
export function formatClockTime(timestamp: number, now = Date.now()): string {
  return new Date(timestamp).toLocaleString(getLocale(), clockOptions(timestamp, now));
}

/** "14:02 – 14:40", with the day where it is not today. */
export function formatSpan(start: number, end: number, now = Date.now()): string {
  return new Intl.DateTimeFormat(getLocale(), clockOptions(start, now)).formatRange(start, end);
}

export function formatNumber(value: number): string {
  return value.toLocaleString(getLocale());
}

/** "1.2M", for numbers whose size says enough. Turkish uses "bin" instead of ambiguous "B". */
export function formatCompact(value: number): string {
  const locale = getLocale();
  if (locale === "tr" && Math.abs(value) >= 1_000 && Math.abs(value) < 1_000_000) {
    const thousands = (value / 1_000).toLocaleString(locale, { maximumFractionDigits: 1 });
    return `${thousands} bin`;
  }
  return value.toLocaleString(locale, { notation: "compact", maximumFractionDigits: 1 });
}

/** Formats a non-negative integer string with locale grouping ("2,000,000" / "2.000.000"). */
export function formatGroupedInt(value: number | string): string {
  const num = typeof value === "number" ? value : parseGroupedInt(value);
  if (!Number.isFinite(num)) return "";
  return Math.max(0, Math.trunc(num)).toLocaleString(getLocale(), { maximumFractionDigits: 0 });
}

/** Parses digits from a grouped integer input string, ignoring locale separators and spaces. */
export function parseGroupedInt(raw: string): number {
  const digits = raw.replace(/\D/g, "");
  if (!digits) return 0;
  const num = Number(digits);
  return Number.isFinite(num) ? Math.trunc(num) : 0;
}

export function formatBytes(bytes: number): string {
  const units = ["byte", "kilobyte", "megabyte", "gigabyte", "terabyte"];
  let value = bytes;
  let unit = 0;
  while (value >= 1024 && unit < units.length - 1) {
    value /= 1024;
    unit += 1;
  }
  return value.toLocaleString(getLocale(), {
    style: "unit",
    unit: units[unit],
    // The short form of bytes is "0 byte".
    unitDisplay: unit === 0 ? "long" : "short",
    maximumFractionDigits: unit === 0 ? 0 : 1,
  });
}

const steps: [Intl.RelativeTimeFormatUnit, number][] = [
  ["year", 31_536_000],
  ["month", 2_592_000],
  ["week", 604_800],
  ["day", 86_400],
  ["hour", 3_600],
  ["minute", 60],
];

/**
 * "5 minutes ago", "in 2 days", "now". Short is for a narrow column: "5 min. ago", but still "last
 * week", because the short form of that saves no room and reads badly.
 */
export function formatRelative(timestamp: number, now = Date.now(), short = false): string {
  const seconds = (timestamp - now) / 1000;
  const [unit, size] = steps.find(([, size]) => Math.abs(seconds) >= size) ?? ["second", Infinity];
  const count = Math.trunc(seconds / size);
  const style = short && Math.abs(count) > 1 ? "short" : "long";
  return new Intl.RelativeTimeFormat(getLocale(), { numeric: "auto", style }).format(count, unit);
}

/** "Nova, Atlas and Website". */
export const listText = (names: string[]) =>
  new Intl.ListFormat(getLocale(), { type: "conjunction" }).format(names);
