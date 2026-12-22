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

/** The heading of a day in a list. */
export const dayHeadClass = "flex h-11 min-w-0 items-center gap-1.5";

export function DayName({ day, today }: { day: string; today: string }) {
  return (
    <h3 className="flex min-w-0 items-center gap-1.5">
      {/* A filled mark stands on the edge itself, other numbers with their text. */}
      <span aria-hidden="true" className={cn(day !== today && "-ml-1")}>
        <DayNumber day={day} today={day === today} large />
      </span>
      <span className={cn("truncate", day !== today && "text-muted-foreground")}>
        {parseDay(day).toLocaleDateString(getLocale(), { weekday: "long" })}
      </span>
    </h3>
  );
}
