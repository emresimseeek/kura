import { getLocale } from "@/i18n";
import { parseDay } from "@/lib/format";
import { cn } from "@/lib/utils";

/** The names of the days above the month. They stay in place when the weeks scroll. */
export function WeekdayNames({
  days,
  marked,
}: {
  days: string[];
  /** The weekday of today, 0 for Sunday. */
  marked: number | undefined;
}) {
  return (
    <div className="sticky top-0 z-20 grid shrink-0 grid-cols-7 border-b bg-background">
      {days.map((day) => {
        const date = parseDay(day);
        return (
          <div
            key={day}
            className={cn(
              "flex h-8 items-center px-2 text-xs",
              date.getDay() !== marked && "text-muted-foreground",
            )}
          >
            <span aria-hidden="true">
              {date.toLocaleDateString(getLocale(), { weekday: "short" })}
            </span>
            <span className="sr-only">
              {date.toLocaleDateString(getLocale(), { weekday: "long" })}
            </span>
          </div>
        );
      })}
    </div>
  );
}
