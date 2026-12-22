import { useDroppable } from "@dnd-kit/core";
import { Plus } from "lucide-react";
import { type ReactNode, useState } from "react";
import type { Issue, Release, Sprint } from "@/api/types";
import { IconButton } from "@/components/icon-button";
import { Button } from "@/components/ui/button";
import { Calendar } from "@/components/ui/calendar";
import { getLocale, t } from "@/i18n";
import { parseDay } from "@/lib/format";
import { cn } from "@/lib/utils";
import { daySpan } from "../calendar-model";
import { type DayContext, DayNumber, longDay, ReleaseMark, SprintMark } from "./day-cell";
import { dayPickerProps } from "./day-picker";
import { EntryRow, rangeText } from "./entry";

interface DayListProps {
  issues: Issue[];
  sprints: Sprint[];
  releases: Release[];
  context: DayContext;
}

/** How many issues that take several days show at first. */
const few = 4;

/** The week on a phone: what takes several days first, then one day below the other. */
export function WeekList({ days, ...props }: DayListProps & { days: string[] }) {
  const { issues, sprints, context } = props;
  const [all, setAll] = useState(false);
  const [first = "", last = ""] = [days[0], days.at(-1)];
  const long = issues.flatMap((issue) => {
    const span = daySpan(issue);
    return span && span[0] !== span[1] && span[0] <= last && span[1] >= first
      ? [{ issue, span }]
      : [];
  });
  const running = sprints.filter(
    (sprint) =>
      sprint.start_date && sprint.end_date && sprint.start_date <= last && sprint.end_date >= first,
  );
  // The days come into view, however much runs through the week.
  const shown = all || long.length <= few + 1 ? long : long.slice(0, few);
  return (
    <div className="px-(--gutter) pb-(--gutter)">
      {(long.length > 0 || running.length > 0) && (
        <section className="border-b pb-3">
          <div className="flex h-11 min-w-0 items-center gap-3">
            <h3 className="min-w-0 flex-1 truncate font-medium">
              {t("planning.calendar.several")}
            </h3>
            {running.map((sprint) => (
              <SprintMark key={sprint.id} sprint={sprint} />
            ))}
          </div>
          <Entries>
            {shown.map(({ issue, span }) => (
              <EntryRow
                key={issue.id}
                issue={issue}
                detail={rangeText(span[0], span[1])}
                context={context.entries}
              />
            ))}
          </Entries>
          {long.length > few + 1 && (
            <Button
              variant="ghost"
              aria-expanded={all}
              className="mt-1 w-full font-normal text-muted-foreground"
              onClick={() => setAll(!all)}
            >
              {all
                ? t("planning.calendar.less")
                : t("planning.calendar.more", { count: long.length - few })}
            </Button>
          )}
        </section>
      )}
      {days.map((day) => (
        <DaySection
          key={day}
          day={day}
          {...props}
          issues={context.issuesOf(day).filter((issue) => {
            const span = daySpan(issue);
            return span?.[0] === span?.[1];
          })}
        />
      ))}
    </div>
  );
}

/** The month on a phone: a small month with a dot for each day with issues, and one day below it. */
export function MonthList({
  day,
  weekStartsOn,
  hasIssues,
  onSelect,
  ...props
}: DayListProps & {
  day: string;
  weekStartsOn: 0 | 1 | 6;
  /** Whether a dot stands below a day. */
  hasIssues: (day: string) => boolean;
  onSelect: (day: string) => void;
}) {
  const { context } = props;
  return (
    <div className="px-(--gutter) pb-(--gutter)">
      <Calendar
        {...dayPickerProps({
          today: context.today,
          weekStartsOn,
          hasIssues,
          onSelect,
        })}
        mode="single"
        required
        month={parseDay(day)}
        selected={parseDay(day)}
        hideNavigation
        className="w-full p-0 pt-2 pb-3"
        classNames={{
          month_caption: "sr-only",
          month: "w-full",
          weekday: "h-8 flex-1 font-normal text-muted-foreground text-xs leading-8",
          week: "flex w-full",
          // The dot of today stands in its round mark, which stays when another day is chosen.
          day: "relative flex h-11 flex-1 items-center justify-center p-0 [&_button]:size-9 [&_button]:flex-none [&_button]:rounded-full [&[aria-selected=true]:not([data-today])_button]:bg-muted [&[aria-selected=true]:not([data-today])_button]:text-foreground data-today:after:bottom-1.5",
        }}
      />
      <DaySection day={day} {...props} issues={context.issuesOf(day)} ranges />
    </div>
  );
}

const Entries = ({ children }: { children: ReactNode }) => (
  <div className="grid grid-cols-1 gap-1">{children}</div>
);

/** One day with its issues. An issue can be dropped on it. */
function DaySection({
  day,
  issues,
  releases,
  ranges,
  context,
}: DayListProps & {
  day: string;
  /** Issues that take several days say which. */
  ranges?: boolean;
}) {
  const { today, preview, onCreate } = context;
  const { setNodeRef } = useDroppable({ id: day });
  return (
    <section
      ref={setNodeRef}
      data-date={day}
      aria-label={longDay(day)}
      className={cn(
        "border-b last:border-b-0",
        issues.length > 0 && "pb-3",
        preview && day >= preview[0] && day <= preview[1] && "bg-muted",
      )}
    >
      <div className="flex h-11 min-w-0 items-center gap-1.5">
        <h3 className="flex min-w-0 items-center gap-1.5">
          {/* A filled mark stands on the edge itself, other numbers with their text. */}
          <span aria-hidden="true" className={cn(day !== today && "-ml-1")}>
            <DayNumber day={day} today={day === today} large />
          </span>
          <span className={cn("truncate", day !== today && "text-muted-foreground")}>
            {parseDay(day).toLocaleDateString(getLocale(), { weekday: "long" })}
          </span>
        </h3>
        {releases
          .filter((release) => release.release_date === day)
          .map((release) => (
            <ReleaseMark key={release.id} release={release} className="ml-2" />
          ))}
        {onCreate && (
          <IconButton
            size="icon"
            edge="end"
            label={`${t("planning.calendar.create")}: ${longDay(day)}`}
            className="ml-auto text-muted-foreground"
            onClick={() => onCreate(day)}
          >
            <Plus aria-hidden="true" />
          </IconButton>
        )}
      </div>
      {issues.length > 0 && (
        <Entries>
          {issues.map((issue) => {
            const span = daySpan(issue);
            return (
              <EntryRow
                key={issue.id}
                issue={issue}
                detail={
                  ranges && span && span[0] !== span[1] ? rangeText(span[0], span[1]) : undefined
                }
                context={context.entries}
              />
            );
          })}
        </Entries>
      )}
    </section>
  );
}
