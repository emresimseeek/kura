import { useDroppable } from "@dnd-kit/core";
import { ChevronDown, ChevronRight, Plus } from "lucide-react";
import type { Issue, Release, Sprint } from "@/api/types";
import { IconButton } from "@/components/icon-button";
import { t } from "@/i18n";
import { cn } from "@/lib/utils";
import { type Work, type WorkGroup, workGroups } from "../work";
import { countText } from "../work-parts";
import { longDay, ReleaseMark, SprintMark } from "./day-cell";
import { DayName } from "./day-number";
import { chevronClass, dayLineClass, numbersClass } from "./layout";
import { doneLine, epicNumbers, type Section, sectionWork } from "./week-lines";

/** Finds the epic of an issue, and its title. */
export interface EpicNames {
  of: (issue: Issue) => string | null;
  title: (id: string) => string | undefined;
}

/** "Fares 6, Refunds 6, Without an epic 1", or nothing where no work is below an epic. */
export function epicText(works: Work[], epics: EpicNames): string {
  const numbers = epicNumbers(works, (issue) => {
    const epic = epics.of(issue);
    return epic !== null && epics.title(epic) !== undefined ? epic : null;
  });
  if (numbers.every(([epic]) => epic === null)) return "";
  return numbers
    .map(([epic, count]) =>
      t("planning.calendar.epicNumber", {
        epic: (epic && epics.title(epic)) ?? t("planning.calendar.noEpic"),
        count,
      }),
    )
    .join(", ");
}

/** What a closed day says: its urgent work, otherwise what is planned, otherwise what was finished. */
function closedText(
  { id, open, done }: Section,
  epics: EpicNames,
): { text: string; urgent: boolean } {
  const urgent = open.filter(({ group }) => group !== "planned");
  const named = urgent.length > 0 ? urgent : open;
  if (named.length === 0) return { text: epicText(done, epics), urgent: false };
  // More titles than this are never in view, and a day can have hundreds.
  const titles = named.slice(0, 12).map(({ issue }) => issue.title);
  // Work over weeks goes on whether anybody looks or not.
  return { text: titles.join(", "), urgent: urgent.length > 0 && id !== "long" };
}

const numberClass: Record<WorkGroup, string> = {
  waiting: "",
  running: "",
  late: "text-destructive",
  planned: "text-muted-foreground",
  done: "text-muted-foreground",
};

/** Where not all numbers fit, these go first. */
const spared: WorkGroup[] = ["planned", "running"];

export const sectionName = ({ id, day }: Section) =>
  day ? longDay(day) : t(id === "long" ? "planning.calendar.long" : "planning.calendar.earlier");

interface DayLineProps {
  section: Section;
  open: boolean;
  /** Its finished issues are in view. */
  finished: boolean;
  /** The one line that Tab reaches. */
  stop: boolean;
  today: string;
  narrow: boolean;
  /** The dragged issue would be due here. */
  target: boolean;
  epics: EpicNames;
  sprints: Sprint[];
  releases: Release[];
  onToggle: (id: string, open: boolean) => void;
  /** Undefined without write access. */
  onCreate: ((day: string) => void) | undefined;
}

/** A day in one line: what is in it as text while it is closed, and its numbers. */
export function DayLine(props: DayLineProps) {
  const { section, open, finished, stop, today, narrow, target, epics, sprints, releases } = props;
  const { onToggle, onCreate } = props;
  const { id, day } = section;
  const now = day === today;
  const { setNodeRef } = useDroppable({ id, disabled: day === null });
  const all = sectionWork(section);
  const works = workGroups.map((group) => ({
    group,
    own: all.filter((work) => work.group === group),
  }));
  const counted = works.filter(({ own }) => own.length > 0);
  const marked = sprints.length + releases.length > 0;
  let numbers = narrow ? counted : works;
  for (const group of spared) {
    if (narrow && numbers.length > (marked ? 2 : 3)) {
      numbers = numbers.filter((number) => number.group !== group);
    }
  }
  const { text, urgent } = closedText(section, epics);
  const create = onCreate && day ? () => onCreate(day) : undefined;
  const label = [
    sectionName(section),
    now && t("planning.today"),
    ...(counted.length > 0
      ? counted.map(({ group, own }) => countText(group, own))
      : [t("planning.calendar.issues", { count: 0 })]),
  ];
  const Chevron = open ? ChevronDown : ChevronRight;
  return (
    <div
      ref={setNodeRef}
      data-date={day ?? undefined}
      data-target={target || undefined}
      className={cn(
        "group/line",
        dayLineClass,
        "hover:bg-muted/60",
        now && "bg-muted/45",
        target && "bg-foreground/10 hover:bg-foreground/10",
      )}
    >
      <h3 className="absolute inset-0">
        <button
          type="button"
          data-line={id}
          data-stop={stop || undefined}
          tabIndex={stop ? 0 : -1}
          aria-label={label.filter(Boolean).join(", ")}
          aria-expanded={counted.length > 0 ? open : undefined}
          aria-description={
            counted.length === 0 && create ? t("planning.calendar.create") : undefined
          }
          onClick={() => (counted.length > 0 ? onToggle(id, !open) : create?.())}
          className={cn(
            "size-full rounded-none outline-none focus-visible:ring-2 focus-visible:ring-ring focus-visible:ring-inset",
            counted.length === 0 && !create && "cursor-default",
          )}
        />
      </h3>
      {counted.length > 0 ? (
        <Chevron aria-hidden="true" className={chevronClass} />
      ) : (
        <span className={chevronClass} />
      )}
      {day ? (
        <DayName day={day} today={now} />
      ) : (
        <span aria-hidden="true" className="whitespace-nowrap text-muted-foreground">
          {sectionName(section)}
        </span>
      )}
      <span className={cn("flex min-w-0 items-center gap-2 @max-xl:pl-2", !narrow && "pr-2")}>
        {sprints.map((sprint) => (
          <SprintMark key={sprint.id} sprint={sprint} short={narrow} className="shrink-0" />
        ))}
        {releases.map((release) => (
          <ReleaseMark key={release.id} release={release} short={narrow} className="shrink-0" />
        ))}
        {!narrow && (
          <>
            <span
              aria-hidden="true"
              className={cn("min-w-0 flex-1 truncate", !urgent && "text-muted-foreground")}
            >
              {!open && text}
            </span>
            {/* Its place is kept, so that nothing moves below the pointer. */}
            <span className="flex size-7 shrink-0 items-center">
              {create && (
                <IconButton
                  label={t("planning.calendar.createOn", { date: longDay(day as string) })}
                  tabIndex={stop ? 0 : -1}
                  className="z-10 text-muted-foreground opacity-0 focus-visible:opacity-100 group-focus-within/line:opacity-100 group-hover/line:opacity-100 pointer-coarse:hidden"
                  onClick={create}
                >
                  <Plus aria-hidden="true" />
                </IconButton>
              )}
            </span>
          </>
        )}
      </span>
      <span className={numbersClass}>
        {numbers.map(({ group, own }) =>
          group === "done" && own.length > 0 ? (
            // The line itself opens the day, and this the finished issues in it as well.
            <button
              key={group}
              type="button"
              tabIndex={-1}
              aria-hidden="true"
              className={cn(
                "relative z-10 h-full rounded-sm text-right hover:text-foreground",
                numberClass[group],
              )}
              onClick={() => {
                onToggle(id, !finished);
                onToggle(doneLine(id), !finished);
              }}
            >
              {countText(group, own)}
            </button>
          ) : (
            <span
              key={group}
              aria-hidden="true"
              className={cn(
                "text-right",
                own.length === 0 && "@max-4xl:hidden",
                numberClass[group],
              )}
            >
              {own.length > 0 && countText(group, own)}
            </span>
          ),
        )}
      </span>
    </div>
  );
}
