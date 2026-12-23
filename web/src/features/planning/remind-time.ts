import { addDays, addYears } from "date-fns";
import { getLocale } from "@/i18n";
import { parseDay, toDay } from "@/lib/format";

/** When a reminder comes on a day that was chosen without a time. */
export const usualTime = "09:00";

/** The days that a menu offers, counted from today: YYYY-MM-DD. */
export function quickDays(today: string) {
  const now = parseDay(today);
  return {
    tomorrow: toDay(addDays(now, 1)),
    // The next one, never today.
    monday: toDay(addDays(now, (8 - now.getDay()) % 7 || 7)),
    twoWeeks: toDay(addDays(now, 14)),
  };
}

/** The last day that the server takes. */
export const lastDay = (today: string) => toDay(addYears(parseDay(today), 2));

/** "Mon, 28 Dec" */
export function shortDay(day: string): string {
  return parseDay(day).toLocaleDateString(getLocale(), {
    weekday: "short",
    day: "numeric",
    month: "short",
  });
}

/** Where the person lives, whatever the clock of the browser says. */
function partsIn(timestamp: number, timeZone: string) {
  const format = new Intl.DateTimeFormat("en", {
    timeZone,
    hourCycle: "h23",
    year: "numeric",
    month: "2-digit",
    day: "2-digit",
    hour: "2-digit",
    minute: "2-digit",
  });
  return Object.fromEntries(
    format.formatToParts(timestamp).map(({ type, value }) => [type, value]),
  );
}

/** The day and time of a reminder, as the fields of the form want them. */
export function clockIn(timestamp: number, timeZone: string) {
  const { year, month, day, hour, minute } = partsIn(timestamp, timeZone);
  return { date: `${year}-${month}-${day}`, time: `${hour}:${minute}` };
}

/** "Monday 09:00" for the next six days, "28 Dec, 09:00" later and the time alone for today. */
export function whenIn(timestamp: number, timeZone: string, today: string): string {
  const locale = getLocale();
  const { date } = clockIn(timestamp, timeZone);
  const { hour12 } = new Intl.DateTimeFormat(locale, { hour: "numeric" }).resolvedOptions();
  const clock = { timeZone, hour: hour12 ? "numeric" : "2-digit", minute: "2-digit" } as const;
  const time = new Intl.DateTimeFormat(locale, clock).format(timestamp);
  if (date === today) return time;
  if (date > today && date < toDay(addDays(parseDay(today), 7))) {
    const weekday = new Intl.DateTimeFormat(locale, { timeZone, weekday: "long" });
    return `${weekday.format(timestamp)} ${time}`;
  }
  return new Intl.DateTimeFormat(locale, {
    ...clock,
    day: "numeric",
    month: "short",
    year: date.slice(0, 4) === today.slice(0, 4) ? undefined : "numeric",
  }).format(timestamp);
}
