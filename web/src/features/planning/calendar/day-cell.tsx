import { useDroppable } from "@dnd-kit/core";
import { Link } from "@tanstack/react-router";
import { IterationCw, Package, Plus } from "lucide-react";
import type { KeyboardEvent, ReactNode } from "react";
import type { Issue, Release, Sprint } from "@/api/types";
import { StatusIcon } from "@/components/issue-icons";
import { Button } from "@/components/ui/button";
import { Popover, PopoverAnchor, PopoverContent } from "@/components/ui/popover";
import { openIssue } from "@/features/issues";
import { useProject, useWorkspace } from "@/features/shell";
import { getLocale, t } from "@/i18n";
import { formatDay, parseDay } from "@/lib/format";
import { cn } from "@/lib/utils";
import type { SprintPiece } from "../calendar-model";
import type { EntryContext } from "./entry";

/** What the days of the month and the week share. */
export interface DayContext {
  today: string;
  /** The one day the keyboard reaches with Tab. */
  cursor: string;
  /** The days the dragged issue would cover. */
  preview: [string, string] | null;
  /** The day whose list is open. */
  listed: string | null;
  onList: (day: string | null) => void;
  /** Undefined without write access. */
  onCreate: ((day: string) => void) | undefined;
  onKeyDown: (event: KeyboardEvent, day: string) => void;
  /** The issues of a day. */
  issuesOf: (day: string) => Issue[];
  entries: EntryContext;
}

export const longDay = (day: string) =>
  parseDay(day).toLocaleDateString(getLocale(), {
    weekday: "long",
    day: "numeric",
    month: "long",
  });

const isWeekend = (day: string) => [0, 6].includes(parseDay(day).getDay());

/**
 * One day, from its line at the top to its line at the bottom. The whole surface is one button, and
 * the entries lie above it.
 */
export function DayCell({
  day,
  column,
  row,
  context,
  children,
}: {
  day: string;
  column: number;
  /** The rows of the grid it covers. */
  row: string;
  context: DayContext;
  /** The line with its number. */
  children?: ReactNode;
}) {
  const { today, cursor, preview, listed, onList, onCreate, onKeyDown, issuesOf } = context;
  const { setNodeRef } = useDroppable({ id: day });
  const count = issuesOf(day).length;
  const label = [
    longDay(day),
    day === today && t("planning.today"),
    t("planning.calendar.issues", { count }),
  ];
  return (
    <div
      ref={setNodeRef}
      data-date={day}
      className={cn(
        "group/day @container relative min-w-0",
        column < 6 && "border-r",
        isWeekend(day) && "bg-muted/50 dark:bg-muted/25",
        preview &&
          day >= preview[0] &&
          day <= preview[1] &&
          "bg-foreground/10 dark:bg-foreground/10",
      )}
      style={{ gridColumn: column + 1, gridRow: row }}
    >
      <button
        type="button"
        data-day-button={day}
        tabIndex={day === cursor ? 0 : -1}
        aria-label={label.filter(Boolean).join(", ")}
        aria-description={onCreate && t("planning.calendar.create")}
        onKeyDown={(event) => onKeyDown(event, day)}
        onClick={() => (onCreate ? onCreate(day) : onList(day))}
        className="absolute inset-0 outline-none focus-visible:ring-2 focus-visible:ring-ring focus-visible:ring-inset"
      />
      {children}
      {listed === day && <DayList day={day} context={context} onClose={() => onList(null)} />}
    </div>
  );
}

/** The number of a day. Today is a filled round mark. */
export function DayNumber({
  day,
  today,
  outside,
  large,
}: {
  day: string;
  today: boolean;
  /** It belongs to another month than the one on screen. */
  outside?: boolean;
  large?: boolean;
}) {
  const date = parseDay(day);
  // The first day says its month, because the days around it belong to another one.
  const first = date.getDate() === 1 && !large && !today;
  return (
    <span
      aria-hidden="true"
      className={cn(
        "flex shrink-0 items-center rounded-full px-1 font-medium tabular-nums",
        large ? "h-6 min-w-6 text-sm" : "h-6 min-w-6 text-xs",
        outside && "font-normal text-muted-foreground",
        today && "justify-center bg-primary text-primary-foreground",
      )}
    >
      {first
        ? date.toLocaleDateString(getLocale(), { day: "numeric", month: "short" })
        : date.getDate()}
    </span>
  );
}

/** Says that a click on the free space of a day creates an issue there. */
export function CreateHint({ className }: { className?: string }) {
  return (
    <Plus
      aria-hidden="true"
      className={cn(
        "size-3.5 shrink-0 text-muted-foreground opacity-0 group-hover/day:opacity-100",
        className,
      )}
    />
  );
}

/** Where a day is narrow, the icon stands alone. */
const markName = "truncate @max-[7rem]:sr-only";
const markClass =
  "pointer-events-auto relative z-10 flex min-w-0 items-center gap-1 rounded-sm text-muted-foreground text-xs hover:text-foreground";

/** The thin line of a sprint below the numbers of its days. Several at once lie above each other. */
export function SprintLine({ piece, row }: { piece: SprintPiece; row: number }) {
  return (
    <span
      aria-hidden="true"
      className={cn(
        "pointer-events-none z-10 h-0.5 self-end",
        piece.sprint.state === "active" ? "bg-foreground/25" : "bg-foreground/12",
        !piece.before && "ml-1 rounded-l-full",
        !piece.after && "mr-1 rounded-r-full",
      )}
      style={{
        gridColumn: `${piece.from + 1} / ${piece.to + 2}`,
        gridRow: row,
        marginBottom: 2 + piece.lane * 3,
      }}
    />
  );
}

export function SprintMark({ sprint, className }: { sprint: Sprint; className?: string }) {
  const workspace = useWorkspace();
  const project = useProject();
  const days =
    sprint.start_date && sprint.end_date
      ? `${formatDay(sprint.start_date)} – ${formatDay(sprint.end_date)}`
      : "";
  return (
    <Link
      to="/w/$slug/p/$projectKey/sprints"
      params={{ slug: workspace.slug, projectKey: project.key }}
      title={`${sprint.name}, ${days}`}
      className={cn(markClass, className)}
    >
      <IterationCw aria-hidden="true" className="size-3 shrink-0" />
      <span className={markName}>{sprint.name}</span>
    </Link>
  );
}

export function ReleaseMark({
  release,
  short,
  className,
}: {
  release: Release;
  /** Another one is so close that there is no room for the name. */
  short?: boolean;
  className?: string;
}) {
  const workspace = useWorkspace();
  const project = useProject();
  const label = t(
    release.state === "planned" ? "planning.calendar.releasePlanned" : "planning.calendar.released",
    { name: release.name },
  );
  return (
    <Link
      to="/w/$slug/p/$projectKey/releases/$releaseId"
      params={{ slug: workspace.slug, projectKey: project.key, releaseId: release.id }}
      title={label}
      aria-label={label}
      className={cn(
        markClass,
        "h-5 border bg-background px-1.5 hover:border-foreground/40",
        release.state === "planned" && "font-medium text-foreground",
        className,
      )}
    >
      <Package aria-hidden="true" className="size-3 shrink-0" />
      <span className={short ? "sr-only" : markName}>{release.name}</span>
    </Link>
  );
}

/** Every issue of one day, beside the day. */
function DayList({
  day,
  context,
  onClose,
}: {
  day: string;
  context: DayContext;
  onClose: () => void;
}) {
  const { onCreate, entries } = context;
  const issues = context
    .issuesOf(day)
    .toSorted((a, b) => Number(a.resolved_at !== null) - Number(b.resolved_at !== null));
  return (
    <Popover open onOpenChange={(open) => !open && onClose()}>
      <PopoverAnchor className="pointer-events-none absolute inset-0" />
      <PopoverContent
        side="right"
        align="start"
        aria-label={longDay(day)}
        className="max-h-[min(24rem,var(--radix-popover-content-available-height))] gap-0 overflow-hidden p-0"
        onCloseAutoFocus={(event) => {
          event.preventDefault();
          if (document.activeElement === document.body) {
            document.querySelector<HTMLElement>(`[data-day-button="${day}"]`)?.focus();
          }
        }}
      >
        <p className="flex h-10 shrink-0 items-center gap-2 border-b px-3 font-medium">
          <span className="min-w-0 truncate">{longDay(day)}</span>
          <span className="ml-auto shrink-0 font-normal text-muted-foreground text-xs tabular-nums">
            {issues.length}
          </span>
        </p>
        {issues.length === 0 ? (
          <p className="px-3 py-4 text-muted-foreground">{t("planning.calendar.free")}</p>
        ) : (
          <ul className="min-h-0 flex-1 overflow-y-auto overscroll-contain p-1">
            {issues.map((issue) => {
              const status = entries.status(issue);
              return (
                <li key={issue.id}>
                  <button
                    type="button"
                    className="flex h-8 w-full min-w-0 items-center gap-2 rounded-md px-2 text-left outline-none hover:bg-muted focus-visible:ring-2 focus-visible:ring-ring focus-visible:ring-inset"
                    title={`${issue.key} ${issue.title}`}
                    onClick={() => {
                      onClose();
                      openIssue(issue.key);
                    }}
                  >
                    {status && <StatusIcon status={status} />}
                    <span
                      className={cn(
                        "min-w-0 flex-1 truncate",
                        issue.resolved_at !== null && "text-muted-foreground",
                      )}
                    >
                      {issue.title}
                    </span>
                    <span className="shrink-0 text-muted-foreground text-xs tabular-nums">
                      {issue.key}
                    </span>
                  </button>
                </li>
              );
            })}
          </ul>
        )}
        {onCreate && (
          <div className="shrink-0 border-t p-1">
            <Button
              variant="ghost"
              className="w-full justify-start gap-2 px-2 font-normal"
              onClick={() => {
                onClose();
                onCreate(day);
              }}
            >
              <Plus aria-hidden="true" />
              {t("planning.calendar.create")}
            </Button>
          </div>
        )}
      </PopoverContent>
    </Popover>
  );
}
