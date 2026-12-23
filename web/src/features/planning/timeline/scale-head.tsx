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
  placeAt,
  quarterOf,
  type TimeScale,
  weekday,
} from "./scale";

interface ScaleProps {
  scale: TimeScale;
  /** The periods in view. The lower ones are what a number stands for. */
  upper: Period[];
  lower: Period[];
  weekStartsOn: number;
}

/** The two lines of days at the top, which stay while the rows scroll. */
export function ScaleHead({
  scale,
  upper,
  lower,
  weekStartsOn,
  left,
  summary,
  children,
}: ScaleProps & {
  /** The first pixel that is in view. */
  left: number;
  /** Stands above the names. */
  summary?: ReactNode;
  /** The line below the days. */
  children?: ReactNode;
}) {
  const { zoom, today, placeOf } = scale;
  const place = ({ start, end }: Period) => ({
    left: placeOf(start),
    width: placeOf(end) - placeOf(start),
  });
  const now = placeAt(zoom, today, weekStartsOn).start;
  return (
    <div className="group/head sticky top-0 z-20 flex shrink-0 bg-background">
      {/* On one line with the days, or with the sprints and releases below them. */}
      <div className="group-has-data-[part=plans]/head:pb-[7px] sticky left-0 z-10 flex w-(--names) shrink-0 items-end gap-2 border-r border-b bg-background pr-[11px] pb-1 pl-(--gutter) text-muted-foreground text-xs leading-5">
        <span className="min-w-0 flex-1 truncate @max-xl:hidden">{summary}</span>
        <span className="shrink-0 @max-xl:hidden">{t("issues.field.due")}</span>
      </div>
      <div className="min-w-0 flex-1">
        <div
          aria-hidden="true"
          className="relative overflow-clip border-b"
          style={{ height: headHeight }}
        >
          {upper.map((period) => {
            const at = place(period);
            // It stays in view until the next one comes too close to read it.
            const room = at.left + at.width - Math.max(left, at.left) - 24;
            const name =
              zoom === "months"
                ? [t("planning.timeline.quarterName", quarterOf(period.start))]
                : [monthAndYear(period.start), monthName(period.start)];
            // The font is 14 px, and titleWidth measures 12.
            const fitting = name.find((text) => (titleWidth(text) * 14) / 12 <= room);
            return (
              <span
                key={period.start}
                className="absolute top-0 h-7 border-l text-sm leading-7"
                style={at}
              >
                {fitting && (
                  <span className="sticky left-(--names) inline-block whitespace-nowrap px-3 font-medium">
                    {fitting}
                  </span>
                )}
              </span>
            );
          })}
          {lower.map((period) => (
            <LowerTick
              key={period.start}
              scale={scale}
              period={period}
              now={period.start === now}
              {...place(period)}
              view={left}
            />
          ))}
        </div>
        {children}
      </div>
    </div>
  );
}

const present = {
  days: "planning.today",
  weeks: "planning.timeline.thisWeek",
} as const;

/** One day, week or month, in the middle of its place. The present one has the mark of today. */
function LowerTick({
  scale: { zoom, today },
  period: { start, end },
  now,
  left,
  width,
  view,
}: {
  scale: TimeScale;
  period: Period;
  now: boolean;
  left: number;
  width: number;
  /** The first pixel that is in view. */
  view: number;
}) {
  let text: string;
  if (zoom === "months") text = monthName(start);
  else if (now) text = t(present[zoom]);
  else if (zoom === "days") text = `${weekday(start)} ${dayOfMonth(start)}`;
  else text = `${dayOfMonth(start)} – ${dayOfMonth(end - 1)}`;

  const mark = now ? 20 : 0;
  const own = titleWidth(text);
  const both = !now || own + mark + 12 <= width;
  const wide = (both ? own : 0) + mark + (now && both ? 6 : 0);
  // One that the names would cut is left out.
  if (left + (width - wide) / 2 < view) return null;
  return (
    <span
      className={cn(
        "absolute bottom-1 flex h-5 items-center justify-center gap-1.5 whitespace-nowrap text-xs tabular-nums",
        now ? "font-medium" : "text-muted-foreground",
      )}
      style={{ left, width }}
    >
      {now ? (
        both && text
      ) : zoom === "days" ? (
        <span>
          {weekday(start)} <span className="text-foreground">{dayOfMonth(start)}</span>
        </span>
      ) : (
        text
      )}
      {now && (
        <span className="flex h-5 min-w-5 items-center justify-center rounded-full bg-primary font-medium text-primary-foreground">
          {dayOfMonth(today)}
        </span>
      )}
    </span>
  );
}

/** What lies behind the bars: the weekends, the periods, and the lines around the present one. */
export function ScaleLines({
  scale,
  upper,
  lower,
  weekStartsOn,
  left,
}: ScaleProps & {
  /** The first pixel that is in view. */
  left: number;
}) {
  const { zoom, today, placeOf } = scale;
  const now = placeAt(zoom, today, weekStartsOn);
  // Days would be too many lines, so there a week begins with one.
  const starts =
    zoom === "days"
      ? lower.filter(({ start }) => placeAt("weeks", start, weekStartsOn).start === start)
      : lower;
  const strong = new Set([now.start, now.end]);
  if (zoom === "months") for (const { start } of upper) strong.add(start);
  // Beside the line of the names another one would only make that thicker.
  const isApart = (day: number) => Math.abs(placeOf(day) - left) > 1;
  return (
    <div
      aria-hidden="true"
      className="pointer-events-none absolute inset-y-0 right-0 left-(--names) overflow-clip"
    >
      {zoom === "days" &&
        lower
          .filter(({ start }) => isWeekend(start))
          .map(({ start, end }) => (
            <span
              key={start}
              className="absolute inset-y-0 bg-muted/60"
              style={{ left: placeOf(start), width: placeOf(end) - placeOf(start) }}
            />
          ))}
      {starts
        .filter(({ start }) => !strong.has(start) && isApart(start))
        .map(({ start }) => (
          <span
            key={start}
            className={cn("absolute inset-y-0 border-l", zoom !== "days" && "border-border/50")}
            style={{ left: placeOf(start) }}
          />
        ))}
      {[...strong].filter(isApart).map((day) => (
        <span key={day} className="absolute inset-y-0 border-l" style={{ left: placeOf(day) }} />
      ))}
    </div>
  );
}
