import { CalendarCog, CircleAlert, Hand } from "lucide-react";
import { type CSSProperties, type KeyboardEvent, type ReactNode, useState } from "react";
import type { Issue, Status } from "@/api/types";
import { IconButton } from "@/components/icon-button";
import { StatusIcon } from "@/components/issue-icons";
import { useMinute } from "@/components/relative-time";
import { Popover, PopoverContent, PopoverTrigger } from "@/components/ui/popover";
import { openIssue } from "@/features/issues";
import { formatElapsed } from "@/features/issues/duration";
import { t } from "@/i18n";
import { formatDay, formatNumber } from "@/lib/format";
import { cn } from "@/lib/utils";
import { statusTint } from "./status-surface";
import type { Work, WorkGroup } from "./work";

// What the calendar and the timeline say about work in the same words, icons and colors.

/** The mark of an issue. What waits has the hand of "Needs you", and all others their status. */
export function WorkMark({
  work,
  status,
  className,
}: {
  work: Work;
  status: Status | undefined;
  className?: string;
}) {
  if (work.group === "waiting") {
    return (
      <Hand
        role="img"
        aria-label={waitName(work.issue, status)}
        className={cn("size-4 shrink-0 text-(--tag-teal)", className)}
      />
    );
  }
  if (work.group === "late") {
    return (
      <CircleAlert
        role="img"
        aria-label={t("issues.mark.overdue")}
        className={cn("size-4 shrink-0 text-destructive", className)}
      />
    );
  }
  return status ? <StatusIcon status={status} className={cn("shrink-0", className)} /> : null;
}

/** The color for statusSurface: that of the status, unless the group says more. */
export function workTint(group: WorkGroup, status?: Status): CSSProperties {
  if (group === "waiting") return statusTint({ color: "teal" });
  if (group === "done") return statusTint({ color: "green" });
  return statusTint(status ?? { color: group === "planned" ? "blue" : "amber" });
}

/** "3 wait for you", or "5 waiting" when some of them wait for somebody else. */
export function countText(group: WorkGroup, works: Work[]): string {
  const count = works.length;
  if (group === "waiting" && works.every(({ issue }) => issue.waits_for_you)) {
    return t("planning.work.waitForYou", { count });
  }
  return t(`planning.work.${group}`, { count });
}

/** What an issue waits for: "Question", or the name of a status such as "Review". */
export function waitName(issue: Issue, status: Status | undefined): string {
  switch (issue.waits_for) {
    case "question":
    case "plan":
    case "approval":
      return t(`planning.work.${issue.waits_for}`);
    case "not_started":
    case "quiet":
      return t(`issues.agent.${issue.waits_for}`);
    default:
      return status?.name ?? "";
  }
}

/**
 * "Question, waits 4 h 50 min" or "1 h 30 min", and nothing when no time is known. Short it is
 * "Question, 4 h 50 min", for a bar. It counts with the clock.
 */
export function WorkTime({
  work,
  status,
  short,
  bare,
}: {
  work: Work;
  status: Status | undefined;
  short?: boolean;
  /** Only the time, where there is no room for what it waits for. */
  bare?: boolean;
}) {
  useMinute();
  const time =
    work.since === null ? "" : formatElapsed(Math.max(0, Date.now() - work.since) / 1000, true);
  if (work.group !== "waiting" || bare) return time;
  const what = waitName(work.issue, status);
  if (!time) return what;
  return t(short ? "planning.work.waitsShort" : "planning.work.waits", { what, time });
}

/** The issues behind a number, in a list beside it. The child is the button with the number. */
export function WorkPopover({
  title,
  works,
  status,
  children,
  onEdit,
  onKeyDown,
}: {
  /** Which ones these are, such as the day and the epic. */
  title: string;
  works: Work[];
  status: (issue: Issue) => Status | undefined;
  children: ReactNode;
  /** Opens the dialog for the dates. Undefined without write access. */
  onEdit?: (issue: Issue) => void;
  /** Moves the dates with the keys that planning.dates.keys describes. */
  onKeyDown?: (event: KeyboardEvent, issue: Issue) => void;
}) {
  const [open, setOpen] = useState(false);
  return (
    <Popover open={open} onOpenChange={setOpen}>
      <PopoverTrigger asChild>{children}</PopoverTrigger>
      <PopoverContent
        aria-label={title}
        className="max-h-[min(24rem,var(--radix-popover-content-available-height))] w-80 gap-0 overflow-hidden p-0"
      >
        <p className="flex h-10 shrink-0 items-center gap-2 border-b px-3 font-medium">
          <span className="min-w-0 truncate">{title}</span>
          <span className="ml-auto shrink-0 font-normal text-muted-foreground text-xs tabular-nums">
            {formatNumber(works.length)}
          </span>
        </p>
        <ul className="min-h-0 flex-1 overflow-y-auto overscroll-contain p-1">
          {works.map((work) => {
            const { issue, group, span } = work;
            const editable = onEdit && group !== "done";
            return (
              <li
                key={issue.id}
                className="flex h-8 items-center rounded-md hover:bg-muted pointer-coarse:h-11"
              >
                <button
                  type="button"
                  className="flex h-full min-w-0 flex-1 items-center gap-2 rounded-md px-2 text-left outline-none focus-visible:ring-2 focus-visible:ring-ring focus-visible:ring-inset"
                  title={`${issue.key} ${issue.title}`}
                  onClick={() => {
                    setOpen(false);
                    openIssue(issue.key);
                  }}
                  onKeyDown={(event) => onKeyDown?.(event, issue)}
                >
                  <WorkMark work={work} status={status(issue)} />
                  <span
                    className={cn(
                      "min-w-0 flex-1 truncate",
                      group === "done" && "text-muted-foreground",
                    )}
                  >
                    {issue.title}
                  </span>
                  {/* The heading says the day, so only what begins earlier has something to add. */}
                  <span className="shrink-0 text-muted-foreground text-xs tabular-nums">
                    {span && span[0] !== span[1] && group !== "done"
                      ? `${formatDay(span[0])} – ${formatDay(span[1])}`
                      : issue.key}
                  </span>
                </button>
                {editable && (
                  <IconButton
                    label={t("planning.dates.title", { key: issue.key })}
                    className="mr-0.5 text-muted-foreground"
                    onClick={() => {
                      setOpen(false);
                      onEdit(issue);
                    }}
                  >
                    <CalendarCog aria-hidden="true" />
                  </IconButton>
                )}
              </li>
            );
          })}
        </ul>
      </PopoverContent>
    </Popover>
  );
}
