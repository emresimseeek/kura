import { getLocale } from "@/i18n";
import { parseDay } from "@/lib/format";
import { cn } from "@/lib/utils";

/** The number of a day. Today is a filled round mark. */
export function DayNumber({
  day,
  today,
  outside,
  large,
}: {
  day: string;
  today: boolean;
  /** It belongs to another month than the one on screen. */
  outside?: boolean;
  large?: boolean;
}) {
  const date = parseDay(day);
  // The first day says its month, because the days around it belong to another one.
  const first = date.getDate() === 1 && !large && !today;
  return (
    <span
      aria-hidden="true"
      className={cn(
        "flex shrink-0 items-center rounded-full px-1 font-medium tabular-nums",
        large ? "h-6 min-w-6 text-sm" : "h-6 min-w-6 text-xs",
        outside && "font-normal text-muted-foreground",
        today && "justify-center bg-primary text-primary-foreground",
      )}
    >
      {first
        ? date.toLocaleDateString(getLocale(), { day: "numeric", month: "short" })
        : date.getDate()}
    </span>
  );
}

/** "Wed 23". The weekday has a width of its own, so that all numbers stand below each other. */
export function DayName({ day, today }: { day: string; today: boolean }) {
  return (
    <span aria-hidden="true" className="flex shrink-0 items-center gap-1">
      <span className={cn("w-8", !today && "text-muted-foreground")}>
        {parseDay(day).toLocaleDateString(getLocale(), { weekday: "short" })}
      </span>
      <DayNumber day={day} today={today} large />
    </span>
  );
}
