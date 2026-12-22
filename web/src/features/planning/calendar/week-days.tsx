import { getLocale, t } from "@/i18n";
import { parseDay } from "@/lib/format";
import { cn } from "@/lib/utils";
import { DayNumber } from "./day-number";

/** The days above the week, with the number of open issues of each once it is known. */
export function WeekDays({
  days,
  today,
  open,
}: {
  days: string[];
  today: string;
  open?: (day: string) => number;
}) {
  return (
    <div className="grid grid-cols-7 border-x">
      {days.map((day, column) => {
        const now = day === today;
        const count = open?.(day) ?? 0;
        return (
          <div
            key={day}
            className={cn(
              "@container flex h-9 min-w-0 items-center gap-0.5 px-2",
              column < 6 && "border-r",
            )}
          >
            <span
              className={cn(
                "shrink-0 text-xs @min-[5rem]:mr-0.5",
                now ? "font-medium" : "text-muted-foreground",
              )}
            >
              <span className="@max-[3.25rem]:hidden">{weekdayName(day, "short")}</span>
              <span className="@min-[3.25rem]:hidden">{weekdayName(day, "narrow")}</span>
            </span>
            <DayNumber day={day} today={now} large />
            {count > 0 && (
              <span
                title={t("planning.calendar.load", { count })}
                className="ml-auto text-muted-foreground text-xs tabular-nums @max-[5rem]:hidden"
              >
                {count}
              </span>
            )}
          </div>
        );
      })}
    </div>
  );
}

const weekdayName = (day: string, weekday: "short" | "narrow") =>
  parseDay(day).toLocaleDateString(getLocale(), { weekday });
