import { getISOWeek } from "date-fns";
import { Check } from "lucide-react";
import { useLayoutEffect, useRef, useState } from "react";
import type { Issue, Release, Sprint } from "@/api/types";
import { t } from "@/i18n";
import { formatNumber, parseDay } from "@/lib/format";
import { cn } from "@/lib/utils";
import { fitBars, weekBars, weekHeights, weekRows, weekSprints } from "../calendar-model";
import type { Work } from "../work";
import { countText, WorkPopover } from "../work-parts";
import {
  CreateHint,
  DayCell,
  type DayContext,
  longDay,
  ReleaseMark,
  SprintLine,
  SprintMark,
} from "./day-cell";
import { DayNumber } from "./day-number";
import { EntryBar } from "./entry";
import { coarse } from "./layout";
import { WeekdayNames } from "./weekday-names";

/** The line of the number with that of a sprint below it, and a bar with the gap below it. */
const head = 32;
const line = 24;
/** Where a week is low, bars are lower too. A finger needs the full height. */
const lowLine = 20;
/** Free room below the last bar of a week, with its line. */
const spare = 6;
/** The least height of a week, however full the others are: room for one bar and "+3 more". */
const least = 82;

interface MonthViewProps {
  weeks: string[][];
  /** 0 to 11. */
  month: number;
  /** The open ones, which stand across their days. */
  issues: Issue[];
  /** What was finished on a day is a number there. */
  doneOn: (day: string) => Work[];
  sprints: Sprint[];
  releases: Release[];
  /** The issue that changed last stays in view. */
  pinned: string | undefined;
  context: DayContext;
  /** Opens the week that begins on a day. */
  onWeek: (day: string) => void;
}

/** The weeks share the height by what is in them, and each shows as many issues as fit. */
export function MonthView({ weeks, ...rest }: MonthViewProps) {
  const box = useRef<HTMLDivElement>(null);
  const [height, setHeight] = useState(0);
  useLayoutEffect(() => {
    const all = box.current;
    if (!all) return;
    const measure = () => setHeight(all.clientHeight);
    measure();
    const observer = new ResizeObserver(measure);
    observer.observe(all);
    return () => observer.disconnect();
  }, []);
  const low = !coarse && height / weeks.length < head + line * 3;
  const pitch = low ? lowLine : line;
  // One person alone does not need to be named on every bar.
  const several = new Set(rest.issues.map((issue) => issue.assignee_id)).size > 1;
  const lanes = weeks.map((days) =>
    weekBars(rest.issues, days).reduce((most, bar) => Math.max(most, bar.lane + 1), 0),
  );
  const above = head + spare;
  const heights = weekHeights(
    weekRows(lanes, height, above, pitch).map((rows) => above + rows * pitch),
    height,
    least,
  );

  // Only when today is in this month, and not in the days around it.
  const now = parseDay(rest.context.today);
  const inMonth = now.getMonth() === rest.month && weeks.flat().includes(rest.context.today);
  const marked = inMonth ? now.getDay() : undefined;

  return (
    <div className="flex min-h-full flex-col">
      <WeekdayNames days={weeks[0] ?? []} marked={marked} />
      <div ref={box} className="flex flex-1 flex-col">
        {weeks.map((days, index) => (
          <Week
            key={days[0]}
            height={heights[index] ?? 0}
            days={days}
            first={index === 0}
            rows={Math.max(1, Math.floor(((heights[index] ?? 0) - head - 1.5) / pitch))}
            low={low}
            several={several}
            {...rest}
          />
        ))}
      </div>
    </div>
  );
}

function Week({
  height,
  days,
  first,
  rows,
  low,
  several,
  month,
  issues,
  doneOn,
  sprints,
  releases,
  pinned,
  context,
  onWeek,
}: Omit<MonthViewProps, "weeks"> & {
  height: number;
  days: string[];
  first: boolean;
  rows: number;
  low: boolean;
  /** The bars say who does it. */
  several: boolean;
}) {
  let fitted = fitBars(weekBars(issues, days), days.length, rows);
  if (pinned && !fitted.shown.some(({ issue }) => issue.id === pinned)) {
    fitted = fitBars(weekBars(issues, days, pinned), days.length, rows);
  }
  const pieces = weekSprints(sprints, days);
  const week = getISOWeek(parseDay(days[3] as string));
  return (
    <div
      className="flex shrink-0 basis-0 border-b pr-(--end) last:border-b-0"
      style={{ flexGrow: height, minHeight: least }}
    >
      <button
        type="button"
        aria-label={t("planning.calendar.openWeek", { week })}
        title={t("planning.calendar.openWeek", { week })}
        data-gutter
        onClick={() => onWeek(days[0] as string)}
        className="flex h-8 w-[calc(var(--gutter)-1px)] shrink-0 items-center justify-center text-muted-foreground text-xs tabular-nums outline-none hover:text-foreground focus-visible:ring-2 focus-visible:ring-ring focus-visible:ring-inset"
      >
        {week}
      </button>
      <div
        className="grid min-w-0 flex-1 grid-cols-7 border-x"
        style={{
          gridTemplateRows: `${head}px repeat(${rows}, ${low ? lowLine : line}px) minmax(0, 1fr)`,
        }}
      >
        {days.map((day, column) => {
          const outside = parseDay(day).getMonth() !== month;
          // A sprint has its name where it starts, or in the first week on screen.
          const starts = pieces.filter(
            (piece) => piece.from === column && (first || !piece.before),
          );
          return (
            <DayCell key={day} day={day} column={column} row="1 / -1" context={context}>
              <div className="pointer-events-none relative flex h-7 items-center gap-1.5 px-1">
                <DayNumber day={day} today={day === context.today} outside={outside} />
                {starts.map(({ sprint }) => (
                  <SprintMark key={sprint.id} sprint={sprint} />
                ))}
                {releases
                  .filter((release) => release.release_date === day)
                  .map((release) => (
                    <ReleaseMark key={release.id} release={release} />
                  ))}
                {context.onCreate && <CreateHint className="ml-auto" />}
                <DoneNumber day={day} works={doneOn(day)} context={context} />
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
            person={several}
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
    </div>
  );
}

/** How much was finished on a day, with the issues in a list. */
function DoneNumber({ day, works, context }: { day: string; works: Work[]; context: DayContext }) {
  if (works.length === 0) return null;
  const label = countText("done", works);
  return (
    <WorkPopover title={longDay(day)} works={works} status={context.entries.status}>
      <button
        type="button"
        aria-label={`${longDay(day)}: ${label}`}
        className={cn(
          "pointer-events-auto relative z-10 flex h-6 shrink-0 items-center gap-1 rounded-sm px-1 text-muted-foreground text-xs tabular-nums outline-none hover:bg-muted hover:text-foreground focus-visible:ring-2 focus-visible:ring-ring",
          !context.onCreate && "ml-auto",
        )}
      >
        <Check aria-hidden="true" className="size-3 @min-[7rem]:hidden" />
        <span className="@min-[7rem]:hidden">{formatNumber(works.length)}</span>
        <span className="@max-[7rem]:hidden">{label}</span>
      </button>
    </WorkPopover>
  );
}
