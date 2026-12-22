import type { ReactNode } from "react";
import { t } from "@/i18n";
import { cn } from "@/lib/utils";
import { headHeight, titleWidth } from "./layout";
import {
  dayOfMonth,
  isWeekend,
  monthAndYear,
  monthName,
  type Period,
  quarterOf,
  weekday,
  type Zoom,
} from "./scale";

interface ScaleProps {
  zoom: Zoom;
  upper: Period[];
  lower: Period[];
  from: number;
  dayWidth: number;
  today: number;
}

/** The two lines of days at the top, which stay while the rows scroll. */
export function ScaleHead({
  zoom,
  upper,
  lower,
  from,
  dayWidth,
  today,
  left,
  issues,
  children,
}: ScaleProps & {
  /** The first pixel that is in view. */
  left: number;
  issues: number;
  /** The line below the days. */
  children?: ReactNode;
}) {
  const place = ({ start, end }: Period) => ({
    left: (start - from) * dayWidth,
    width: (end - start) * dayWidth,
  });
  const middle = (today + 0.5 - from) * dayWidth;
  // Names that would be cut on the left, or lie under the mark of today, are left out.
  const shown = lower.filter((period) => {
    const at = place(period).left;
    if (zoom === "weeks") return at + 6 >= left;
    return at + 8 >= left && (zoom === "quarters" || Math.abs(at + 15 - middle) > 22);
  });
  return (
    <div className="sticky top-0 z-20 flex shrink-0 bg-background">
      <div className="sticky left-0 z-10 flex w-(--names) shrink-0 items-end gap-2 border-r border-b bg-background pr-[11px] pb-1.5 pl-(--gutter) text-muted-foreground text-xs leading-5">
        <span className="min-w-0 flex-1 truncate tabular-nums">
          {issues > 0 && t("planning.timeline.count", { count: issues })}
        </span>
        <span className="w-16 shrink-0 text-right @max-xl:hidden">{t("issues.field.due")}</span>
      </div>
      <div className="min-w-0 flex-1">
        <div
          aria-hidden="true"
          className="relative overflow-clip border-b"
          style={{ height: headHeight }}
        >
          {upper.map((period) => {
            const name =
              zoom === "quarters"
                ? t("planning.timeline.quarterName", quarterOf(period.start))
                : monthAndYear(period.start);
            const at = place(period);
            return (
              <span
                key={period.start}
                className="absolute top-0 h-6 border-l text-sm leading-6"
                style={at}
              >
                {/* Stays in view until the next one comes too close to read it. */}
                {at.left + at.width - Math.max(left, at.left) >= titleWidth(name) + 16 && (
                  <span className="sticky left-(--names) inline-block whitespace-nowrap px-2 font-medium">
                    {name}
                  </span>
                )}
              </span>
            );
          })}
          {shown.map((period) => (
            <LowerTick
              key={period.start}
              zoom={zoom}
              period={period}
              style={place(period)}
              today={today}
            />
          ))}
          {zoom === "months" && (
            <TodayMark className="absolute bottom-0.5 -translate-x-1/2" left={middle} day={today} />
          )}
        </div>
        {children}
      </div>
      {zoom === "quarters" && (
        // The names of the months need the line of days, so the mark stands on the edge.
        <div className="pointer-events-none absolute inset-y-0 right-0 left-(--names) overflow-x-clip">
          <span
            className="absolute -bottom-1 size-2 -translate-x-1/2 rounded-full bg-primary"
            style={{ left: middle }}
          />
        </div>
      )}
    </div>
  );
}

function TodayMark({ day, left, className }: { day: number; left?: number; className?: string }) {
  return (
    <span
      className={cn(
        "flex h-5 min-w-5 items-center justify-center rounded-full bg-primary font-medium text-primary-foreground text-xs tabular-nums",
        className,
      )}
      style={{ left }}
    >
      {dayOfMonth(day)}
    </span>
  );
}

function LowerTick({
  zoom,
  period: { start },
  style,
  today,
}: {
  zoom: Zoom;
  period: Period;
  style: { left: number; width: number };
  today: number;
}) {
  if (zoom === "weeks") {
    const now = start === today;
    return (
      <span
        className="absolute bottom-0.5 flex h-5 items-center justify-center gap-1 text-muted-foreground text-xs tabular-nums"
        style={style}
      >
        {now ? (
          <TodayMark day={start} />
        ) : (
          <>
            {weekday(start)}
            <span className={cn(!isWeekend(start) && "text-foreground")}>{dayOfMonth(start)}</span>
          </>
        )}
      </span>
    );
  }
  return (
    <span
      className="absolute bottom-0.5 h-5 truncate px-2 text-muted-foreground text-xs tabular-nums leading-5"
      style={style}
    >
      {zoom === "months" ? dayOfMonth(start) : monthName(start)}
    </span>
  );
}

/** What lies behind the bars: the periods, the weekends and today. */
export function ScaleLines({ zoom, upper, lower, from, dayWidth, today }: ScaleProps) {
  const at = (day: number) => (day - from) * dayWidth;
  const starts = new Set(upper.map((period) => period.start));
  return (
    <div
      aria-hidden="true"
      className="pointer-events-none absolute inset-y-0 right-0 left-(--names) overflow-clip"
    >
      {zoom === "weeks" &&
        lower
          .filter(({ start }) => isWeekend(start))
          .map(({ start }) => (
            <span
              key={start}
              className="absolute inset-y-0 bg-muted/60"
              style={{ left: at(start), width: dayWidth }}
            />
          ))}
      {zoom !== "weeks" &&
        lower
          .filter(({ start }) => !starts.has(start))
          .map(({ start }) => (
            <span
              key={start}
              className="absolute inset-y-0 border-border/50 border-l"
              style={{ left: at(start) }}
            />
          ))}
      {upper.map(({ start }) => (
        <span key={start} className="absolute inset-y-0 border-l" style={{ left: at(start) }} />
      ))}
      <span
        className="absolute inset-y-0 -ml-px border-primary border-l"
        style={{ left: at(today + 0.5) }}
      />
    </div>
  );
}
