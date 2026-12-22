import { type Ref, useLayoutEffect, useRef, useState } from "react";
import type { Issue, Release, Sprint } from "@/api/types";
import { t } from "@/i18n";
import { parseDay } from "@/lib/format";
import { fitBars, weekBars, weekSprints } from "../calendar-model";
import {
  CreateHint,
  DayCell,
  type DayContext,
  DayNumber,
  longDay,
  ReleaseMark,
  SprintLine,
  SprintMark,
} from "./day-cell";
import { EntryBar } from "./entry";
import { WeekdayNames } from "./weekday-names";

/** The line of the number, and a bar with the gap below it. */
const head = 28;
const line = 24;
/** Where a week is low, bars are lower too. A finger needs the full height. */
const lowLine = 20;
const coarse = window.matchMedia("(pointer: coarse)").matches;

interface MonthViewProps {
  weeks: string[][];
  /** 0 to 11. */
  month: number;
  issues: Issue[];
  sprints: Sprint[];
  releases: Release[];
  /** The issue that changed last stays in view. */
  pinned: string | undefined;
  context: DayContext;
}

/** The weeks share the height, and each day shows as many issues as that leaves room for. */
export function MonthView({ weeks, ...rest }: MonthViewProps) {
  const box = useRef<HTMLDivElement>(null);
  const [height, setHeight] = useState(0);
  const count = weeks.length;
  // biome-ignore lint/correctness/useExhaustiveDependencies: another number of weeks changes the height of one
  useLayoutEffect(() => {
    const week = box.current;
    if (!week) return;
    const measure = () => setHeight(week.clientHeight);
    measure();
    const observer = new ResizeObserver(measure);
    observer.observe(week);
    return () => observer.disconnect();
  }, [count]);
  const rowsOf = (pitch: number) => Math.max(1, Math.floor((height - head) / pitch));
  const low = !coarse && rowsOf(line) < 3;
  const rows = rowsOf(low ? lowLine : line);

  // Only when today is in this month, and not in the days around it.
  const now = parseDay(rest.context.today);
  const inMonth = now.getMonth() === rest.month && weeks.flat().includes(rest.context.today);
  const marked = inMonth ? now.getDay() : undefined;

  return (
    <div className="flex min-h-full flex-col">
      <WeekdayNames days={weeks[0] ?? []} marked={marked} />
      {weeks.map((days, index) => (
        <Week
          key={days[0]}
          ref={index === 0 ? box : undefined}
          days={days}
          first={index === 0}
          rows={rows}
          low={low}
          {...rest}
        />
      ))}
    </div>
  );
}

function Week({
  ref,
  days,
  first,
  rows,
  low,
  month,
  issues,
  sprints,
  releases,
  pinned,
  context,
}: Omit<MonthViewProps, "weeks"> & {
  ref: Ref<HTMLDivElement> | undefined;
  days: string[];
  first: boolean;
  rows: number;
  low: boolean;
}) {
  let fitted = fitBars(weekBars(issues, days), days.length, rows);
  if (pinned && !fitted.shown.some(({ issue }) => issue.id === pinned)) {
    fitted = fitBars(weekBars(issues, days, pinned), days.length, rows);
  }
  const pieces = weekSprints(sprints, days);
  return (
    <div
      ref={ref}
      className="grid min-h-20 flex-1 basis-0 grid-cols-7 border-b last:border-b-0"
      style={{
        gridTemplateRows: `${head}px repeat(${rows}, ${low ? lowLine : line}px) minmax(0, 1fr)`,
      }}
    >
      {days.map((day, column) => {
        const outside = parseDay(day).getMonth() !== month;
        // A sprint has its name where it starts, or in the first week on screen.
        const starts = pieces.filter((piece) => piece.from === column && (first || !piece.before));
        return (
          <DayCell key={day} day={day} column={column} row="1 / -1" context={context}>
            <div className="pointer-events-none relative flex h-7 items-center gap-1.5 px-1 pt-0.5">
              <DayNumber day={day} today={day === context.today} outside={outside} />
              {starts.map(({ sprint }) => (
                <SprintMark key={sprint.id} sprint={sprint} />
              ))}
              {releases
                .filter((release) => release.release_date === day)
                .map((release) => (
                  <ReleaseMark key={release.id} release={release} />
                ))}
              {context.onCreate && <CreateHint className="absolute top-1.5 right-1.5" />}
            </div>
          </DayCell>
        );
      })}
      {pieces.map((piece) => (
        <SprintLine key={piece.sprint.id} piece={piece} row={1} />
      ))}
      {fitted.shown.map((bar) => (
        <EntryBar
          key={bar.issue.id}
          bar={bar}
          week={days[0] as string}
          first={first}
          above={1}
          size={low ? "low" : "usual"}
          context={context.entries}
        />
      ))}
      {days.map((day, column) => {
        const count = fitted.hidden[column];
        if (!count) return null;
        const label = t("planning.calendar.more", { count });
        return (
          <button
            key={day}
            type="button"
            aria-haspopup="dialog"
            aria-expanded={context.listed === day}
            aria-label={`${longDay(day)}: ${label}`}
            onClick={() => context.onList(day)}
            className="z-10 mr-[5px] mb-0.5 ml-1 flex min-w-0 items-center rounded-sm px-1 text-left text-muted-foreground text-xs outline-none hover:bg-muted hover:text-foreground focus-visible:ring-2 focus-visible:ring-ring"
            style={{ gridColumn: column + 1, gridRow: rows + 1 }}
          >
            <span className="truncate">{label}</span>
          </button>
        );
      })}
    </div>
  );
}
