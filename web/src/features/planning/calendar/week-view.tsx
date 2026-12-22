import { getISOWeek } from "date-fns";
import type { Issue, Person, Release, Sprint } from "@/api/types";
import { UserAvatar } from "@/components/user-avatar";
import { getLocale, t } from "@/i18n";
import { parseDay } from "@/lib/format";
import { cn } from "@/lib/utils";
import { type Bar, weekBars, weekPeople, weekSprints } from "../calendar-model";
import {
  CreateHint,
  DayCell,
  type DayContext,
  DayNumber,
  ReleaseMark,
  SprintLine,
  SprintMark,
} from "./day-cell";
import { EntryBar } from "./entry";

/** A bar of 28 px and the gap below it. */
const line = 34;

/**
 * Every issue across its days. With work of several people everybody has a row, as high as what is
 * in it, and what nobody has yet comes last.
 */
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
  const people = weekPeople(issues, days, (id) => context.entries.user(id)?.name ?? "");
  const all = weekBars(issues, days);
  // One person alone does not need to be named on every bar.
  const several = new Set(all.map(({ issue }) => issue.assignee_id)).size > 1;
  const pieces = weekSprints(sprints, days);
  const due = releases.filter(({ release_date: day }) => day && days.includes(day));
  const marks = days
    .map((day, column) => ({
      column,
      starting: pieces.filter((piece) => piece.from === column),
      released: due.filter((release) => release.release_date === day),
    }))
    .filter(({ starting, released }) => starting.length + released.length > 0)
    // The name of a sprint has the days of the sprint for itself, up to the next mark.
    .map((mark, index, all) => ({
      ...mark,
      end: Math.min(
        all[index + 1]?.column ?? 7,
        Math.max(mark.column, ...mark.starting.map(({ to }) => to)) + 1,
      ),
    }));
  const marked = marks.length > 0;
  // One track for the names or, without them, for the room at the edge.
  const columns = cn(
    "grid pr-(--end)",
    people
      ? "grid-cols-[13rem_minmax(0,1fr)]"
      : "grid-cols-[calc(var(--gutter)-1px)_minmax(0,1fr)]",
  );
  const lines = (bars: Bar[], person: boolean) => (
    <div
      className={cn(
        "grid grid-cols-7 border-x border-x-transparent *:pointer-events-auto",
        // The first bar stands on the line of the name beside it.
        people ? "pt-4 pb-2.5" : "py-2",
      )}
      style={{ gridAutoRows: line }}
    >
      {bars.map((bar) => (
        <EntryBar
          key={bar.issue.id}
          bar={bar}
          week={days[0] as string}
          first
          above={0}
          size="large"
          person={person}
          context={context.entries}
        />
      ))}
    </div>
  );
  return (
    <div className="flex min-h-full flex-col">
      <div className={cn(columns, "sticky top-0 z-20 shrink-0 border-b bg-background")}>
        <span
          aria-hidden="true"
          className={cn(
            "flex h-9 items-center text-muted-foreground text-xs tabular-nums",
            people ? "pl-(--gutter)" : "justify-center",
          )}
        >
          {people ? t("planning.calendar.person") : getISOWeek(parseDay(days[3] as string))}
        </span>
        <div className="grid grid-cols-7 border-x">
          {days.map((day, column) => {
            const now = day === context.today;
            const open = context.issuesOf(day).filter((issue) => issue.resolved_at === null).length;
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
                {open > 0 && (
                  <span
                    title={t("planning.calendar.load", { count: open })}
                    className="ml-auto text-muted-foreground text-xs tabular-nums @max-[5rem]:hidden"
                  >
                    {open}
                  </span>
                )}
              </div>
            );
          })}
        </div>
        {marked && (
          <>
            <span />
            <div className="grid h-8 grid-cols-7 border-x">
              {pieces.map((piece) => (
                <SprintLine key={piece.sprint.id} piece={piece} row={1} />
              ))}
              {days.map((day, column) => (
                <span
                  key={day}
                  className={cn(column < 6 && "border-r")}
                  style={{ gridColumn: column + 1, gridRow: 1 }}
                />
              ))}
              {marks.map(({ column, end, starting, released }) => (
                <div
                  key={column}
                  className="@container z-10 flex min-w-0 items-center gap-2 px-2 pb-1"
                  style={{ gridColumn: `${column + 1} / ${end + 1}`, gridRow: 1 }}
                >
                  {starting.map(({ sprint }) => (
                    <SprintMark key={sprint.id} sprint={sprint} />
                  ))}
                  {released.map((release) => (
                    <ReleaseMark key={release.id} release={release} />
                  ))}
                </div>
              ))}
            </div>
          </>
        )}
      </div>
      <div className="relative flex flex-1 flex-col">
        {/* The days lie behind all rows, so that an issue can be dropped anywhere in them. */}
        <div className={cn(columns, "absolute inset-0")}>
          <span />
          <div className="grid grid-cols-7 border-x">
            {days.map((day, column) => (
              <DayCell key={day} day={day} column={column} row="1 / -1" context={context}>
                {context.onCreate && (
                  <CreateHint className="pointer-events-none absolute right-2 bottom-2" />
                )}
              </DayCell>
            ))}
          </div>
        </div>
        {people ? (
          people.map(({ id, bars }) => (
            <section key={id} className={cn(columns, "pointer-events-none relative border-b")}>
              <PersonHead
                below={marked ? 69 : 37}
                person={context.entries.user(id)}
                open={bars.filter(({ issue }) => issue.resolved_at === null).length}
              />
              {lines(bars, false)}
            </section>
          ))
        ) : (
          <div className={cn(columns, "pointer-events-none relative")}>
            <span />
            {lines(all, several)}
          </div>
        )}
      </div>
    </div>
  );
}

const weekdayName = (day: string, weekday: "short" | "narrow") =>
  parseDay(day).toLocaleDateString(getLocale(), { weekday });

/** Stays in view while the row of the person is longer than the window. */
function PersonHead({
  person,
  open,
  below,
}: {
  person: Person | undefined;
  open: number;
  /** The height of the days above, which stay too. */
  below: number;
}) {
  return (
    <h3
      style={{ top: below }}
      className="sticky flex h-15 min-w-0 items-center gap-2 self-start pr-3 pl-(--gutter)"
    >
      <UserAvatar user={person ?? null} size="md" decorative />
      <span className="grid min-w-0">
        <span className="truncate font-medium">
          {person?.name ?? t("planning.calendar.nobody")}
        </span>
        <span className="text-muted-foreground text-xs tabular-nums">
          {t("planning.calendar.load", { count: open })}
        </span>
      </span>
    </h3>
  );
}
