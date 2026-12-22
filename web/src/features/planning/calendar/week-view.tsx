import type { Issue, Release, Sprint } from "@/api/types";
import { getLocale } from "@/i18n";
import { parseDay } from "@/lib/format";
import { cn } from "@/lib/utils";
import { daySpan, weekBars, weekSprints } from "../calendar-model";
import {
  CreateHint,
  DayCell,
  type DayContext,
  DayNumber,
  ReleaseMark,
  SprintLine,
  SprintMark,
} from "./day-cell";
import { EntryBar, EntryCard } from "./entry";

const isLong = (issue: Issue) => {
  const span = daySpan(issue);
  return span !== null && span[0] !== span[1];
};

/** Issues of several days lie on top, those of one day stand below in the column of their day. */
export function WeekView({
  days,
  issues,
  sprints,
  releases,
  context,
}: {
  days: string[];
  issues: Issue[];
  sprints: Sprint[];
  releases: Release[];
  context: DayContext;
}) {
  const bars = weekBars(issues.filter(isLong), days);
  // One lane each, in the order of all other days: open ones first.
  const single = weekBars(
    issues.filter((issue) => !isLong(issue)),
    days,
  );
  const pieces = weekSprints(sprints, days);
  const due = releases.filter(({ release_date: day }) => day && days.includes(day));
  const lanes = Math.max(0, ...bars.map((bar) => bar.lane + 1));
  const marked = pieces.length > 0 || due.length > 0;
  return (
    <div className="flex min-h-full flex-col">
      <div className="sticky top-0 z-20 grid shrink-0 grid-cols-7 border-b bg-background">
        {days.map((day, column) => (
          <div
            key={day}
            className={cn("flex h-10 min-w-0 items-center gap-1 px-2", column < 6 && "border-r")}
          >
            <span className={cn("truncate", day !== context.today && "text-muted-foreground")}>
              {parseDay(day).toLocaleDateString(getLocale(), { weekday: "short" })}
            </span>
            <DayNumber day={day} today={day === context.today} large />
          </div>
        ))}
      </div>
      <div
        className="grid flex-1 grid-cols-7"
        style={{
          gridTemplateRows: `${marked ? 28 : 0}px ${lanes ? 4 : 0}px ${lanes ? `repeat(${lanes}, 32px) ` : ""}minmax(0, 1fr)`,
        }}
      >
        {days.map((day, column) => (
          <DayCell key={day} day={day} column={column} row="1 / -1" context={context}>
            {context.onCreate && (
              <CreateHint className="pointer-events-none absolute right-2 bottom-2 size-4" />
            )}
          </DayCell>
        ))}
        {pieces.map((piece) => (
          <SprintLine key={piece.sprint.id} piece={piece} row={1} />
        ))}
        {marked &&
          days.map((day, column) => (
            <div
              key={day}
              className="pointer-events-none z-10 flex min-w-0 items-center gap-2 px-2 pt-1"
              style={{ gridColumn: column + 1, gridRow: 1 }}
            >
              {pieces
                .filter((piece) => piece.from === column)
                .map(({ sprint }) => (
                  <SprintMark key={sprint.id} sprint={sprint} />
                ))}
              {due
                .filter((release) => release.release_date === day)
                .map((release) => (
                  <ReleaseMark key={release.id} release={release} />
                ))}
            </div>
          ))}
        {bars.map((bar) => (
          <EntryBar
            key={bar.issue.id}
            bar={bar}
            week={days[0] as string}
            first
            above={2}
            size="large"
            context={context.entries}
          />
        ))}
        {days.map((day, column) => (
          <div
            key={day}
            className={cn(
              "pointer-events-none z-10 flex min-w-0 flex-col gap-1 pt-1 pb-8 pl-1 *:pointer-events-auto",
              column < 6 ? "pr-[5px]" : "pr-1",
            )}
            style={{ gridColumn: column + 1, gridRow: -2 }}
          >
            {single
              .filter((bar) => bar.from === column)
              .map(({ issue }) => (
                <EntryCard key={issue.id} issue={issue} context={context.entries} />
              ))}
          </div>
        ))}
      </div>
    </div>
  );
}
