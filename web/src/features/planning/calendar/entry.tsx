import { useDraggable } from "@dnd-kit/core";
import { CircleAlert } from "lucide-react";
import type { CSSProperties, KeyboardEvent, ReactNode, RefObject } from "react";
import type { Issue, Person, Status } from "@/api/types";
import { PriorityIcon, StatusIcon } from "@/components/issue-icons";
import { UserAvatar } from "@/components/user-avatar";
import { openIssue } from "@/features/issues";
import { t } from "@/i18n";
import { colorValue } from "@/lib/colors";
import { formatDay } from "@/lib/format";
import { cn } from "@/lib/utils";
import { type Bar, daySpan } from "../calendar-model";
import type { Mode } from "../timeline-model";

/** What every entry of the calendar needs, whatever it looks like. */
export interface EntryContext {
  writable: boolean;
  today: string;
  status: (issue: Issue) => Status | undefined;
  user: (id: string | null) => Person | undefined;
  /** The ID of the text that explains the keys of an entry. */
  keysId: string;
  onKeyDown: (event: KeyboardEvent, issue: Issue) => void;
  /** The entry that takes the focus when it appears, see focusName. */
  focus: RefObject<string | null>;
}

/** What a drag takes along. */
export interface DragData {
  issue: Issue;
  mode: Mode;
}

/** Names an issue at one place in time, so the focus finds it again after it moved. */
export function focusName(issue: Issue): string {
  const [start, end] = daySpan(issue) ?? [];
  return `${issue.id}:${start}:${end}`;
}

export const rangeText = (start: string, end: string) =>
  start === end ? formatDay(start) : `${formatDay(start)} – ${formatDay(end)}`;

const isOverdue = (issue: Issue, today: string) =>
  issue.resolved_at === null && issue.due_date !== null && issue.due_date < today;

function entryLabel(issue: Issue, today: string): string {
  const [start, end] = daySpan(issue) as [string, string];
  const label = t("planning.calendar.bar", {
    key: issue.key,
    title: issue.title,
    start: formatDay(start),
    end: formatDay(end),
  });
  return isOverdue(issue, today) ? `${label}, ${t("issues.mark.overdue")}` : label;
}

/** The status as a light surface. Finished issues step back. */
const surface =
  "text-left text-xs outline-none focus-visible:ring-2 focus-visible:ring-ring bg-[color-mix(in_oklab,var(--tint)_var(--share),var(--background))]";
const open = "[--share:14%] hover:[--share:24%] dark:[--share:22%] dark:hover:[--share:32%]";
const done =
  "text-muted-foreground [--share:7%] hover:[--share:14%] dark:[--share:11%] dark:hover:[--share:18%]";

/** Gray has no color of its own to show, so the same share of it would look heavier. */
const tint = (status: Status | undefined) => {
  const color = colorValue(status?.color ?? "gray");
  const gray = color === colorValue("gray");
  return {
    "--tint": gray ? `color-mix(in oklab, ${color} 60%, var(--background))` : color,
  } as CSSProperties;
};

function OverdueMark() {
  return <CircleAlert aria-hidden="true" className="size-3.5 shrink-0 text-destructive" />;
}

function useEntry(issue: Issue, id: string, context: EntryContext) {
  const { writable, today, keysId, onKeyDown, focus } = context;
  const { setNodeRef, listeners, isDragging } = useDraggable({
    id: `${issue.id}:${id}`,
    data: { issue, mode: "move" } satisfies DragData,
    disabled: !writable,
  });
  const label = entryLabel(issue, today);
  return {
    isDragging,
    props: {
      type: "button" as const,
      ref: (element: HTMLButtonElement | null) => {
        setNodeRef(element);
        if (element && focus.current === focusName(issue)) {
          element.focus();
          focus.current = null;
        }
      },
      ...listeners,
      onKeyDown: (event: KeyboardEvent) => onKeyDown(event, issue),
      onClick: () => openIssue(issue.key),
      "aria-label": label,
      "aria-describedby": writable ? keysId : undefined,
      title: label,
      style: tint(context.status(issue)),
    },
  };
}

const heights = { low: "h-4.5", usual: "h-5.5", large: "h-7 px-1.5" };

interface BarProps {
  bar: Bar;
  /** The first day of its week. */
  week: string;
  /** The week is the first one on screen. */
  first: boolean;
  /** Rows of the grid above the first bar. */
  above: number;
  size: keyof typeof heights;
  context: EntryContext;
}

/** One line across the days of an issue. */
export function EntryBar({ bar, week, first, above, size, context }: BarProps) {
  const { issue, lane, from, to, before, after } = bar;
  const { isDragging, props } = useEntry(issue, `move:${week}:${from}`, context);
  const status = context.status(issue);
  const [start, end] = daySpan(issue) as [string, string];
  return (
    <div
      className={cn(
        "group/entry @container relative z-10 min-w-0",
        !before && "pl-1",
        // The line between two days belongs to the first one.
        !after && (to < 6 ? "pr-[5px]" : "pr-1"),
      )}
      style={{ gridColumn: `${from + 1} / ${to + 2}`, gridRow: lane + above + 1 }}
    >
      <div className="relative">
        <button
          {...props}
          // An issue that goes on from the week above is one stop for the keyboard, not two.
          tabIndex={before && !first ? -1 : 0}
          className={cn(
            surface,
            issue.resolved_at === null ? open : done,
            "flex w-full min-w-0 items-center gap-1.5 rounded-sm px-1",
            heights[size],
            before && "rounded-l-none pl-2",
            after && "rounded-r-none",
            context.writable && "touch-manipulation active:cursor-grabbing",
            isDragging && "opacity-40",
          )}
        >
          {status && <StatusIcon status={status} decorative className="size-3.5" />}
          <span className="@max-[10rem]:hidden shrink-0 text-muted-foreground tabular-nums">
            {issue.key}
          </span>
          <span className="min-w-0 flex-1 truncate">{issue.title}</span>
          {!after && isOverdue(issue, context.today) && <OverdueMark />}
        </button>
        {context.writable && !before && <Handle issue={issue} mode="start" day={start} />}
        {context.writable && !after && <Handle issue={issue} mode="end" day={end} />}
      </div>
    </div>
  );
}

/** An issue of one day in the week view, with its whole title. */
export function EntryCard({ issue, context }: { issue: Issue; context: EntryContext }) {
  const { isDragging, props } = useEntry(issue, "card", context);
  const status = context.status(issue);
  const assignee = context.user(issue.assignee_id);
  const [start, end] = daySpan(issue) as [string, string];
  return (
    <div className="group/entry relative min-w-0">
      <button
        {...props}
        className={cn(
          surface,
          issue.resolved_at === null ? open : done,
          "grid w-full gap-1 rounded-md p-2",
          context.writable && "touch-manipulation active:cursor-grabbing",
          isDragging && "opacity-40",
        )}
      >
        <span className="line-clamp-3 break-words">
          {status && (
            <StatusIcon
              status={status}
              decorative
              className="mr-1.5 inline-block size-3.5 align-[-0.1875rem]"
            />
          )}
          {issue.title}
        </span>
        <span className="flex h-4 min-w-0 items-center gap-1">
          <span className="mr-auto min-w-0 truncate text-muted-foreground tabular-nums">
            {issue.key}
          </span>
          {isOverdue(issue, context.today) && <OverdueMark />}
          {/* Only what stands out, the others are on the issue itself. */}
          {(issue.priority === "urgent" || issue.priority === "high") && (
            <PriorityIcon priority={issue.priority} decorative className="size-3.5" />
          )}
          {assignee && <UserAvatar user={assignee} size="xs" decorative />}
        </span>
      </button>
      {context.writable && <Handle issue={issue} mode="start" day={start} />}
      {context.writable && <Handle issue={issue} mode="end" day={end} />}
    </div>
  );
}

/** An issue as a line of a list by day, on a phone. */
export function EntryRow({
  issue,
  detail,
  context,
}: {
  issue: Issue;
  /** Instead of the key, such as the days it takes. */
  detail?: ReactNode;
  context: EntryContext;
}) {
  const { isDragging, props } = useEntry(issue, "row", context);
  const status = context.status(issue);
  return (
    <button
      {...props}
      className={cn(
        surface,
        issue.resolved_at === null ? open : done,
        "flex h-10 w-full min-w-0 items-center gap-2 rounded-md px-3 text-sm",
        context.writable && "touch-manipulation",
        isDragging && "opacity-40",
      )}
    >
      {status && <StatusIcon status={status} decorative />}
      <span className="min-w-0 flex-1 truncate">{issue.title}</span>
      {isOverdue(issue, context.today) && <OverdueMark />}
      <span className="shrink-0 text-muted-foreground text-xs tabular-nums">
        {detail ?? issue.key}
      </span>
    </button>
  );
}

/** What follows the pointer. It is as large as what was taken. */
export function DraggedEntry({ issue, status }: { issue: Issue; status: Status | undefined }) {
  return (
    <div
      className={cn(
        surface,
        open,
        "flex h-7 w-full cursor-grabbing items-center gap-1.5 rounded-sm px-1.5 shadow-md",
      )}
      style={tint(status)}
    >
      {status && <StatusIcon status={status} decorative className="size-3.5" />}
      <span className="min-w-0 flex-1 truncate">{issue.title}</span>
    </div>
  );
}

/** An end of an entry, dragged with the pointer. The keyboard does the same on the entry itself. */
function Handle({ issue, mode, day }: { issue: Issue; mode: Mode; day: string }) {
  const { setNodeRef, listeners } = useDraggable({
    id: `${issue.id}:${mode}:${day}`,
    data: { issue, mode } satisfies DragData,
  });
  return (
    <span
      ref={setNodeRef}
      {...listeners}
      aria-hidden="true"
      className={cn(
        "absolute inset-y-1 w-1.5 cursor-ew-resize touch-none after:absolute after:inset-y-0.5 after:left-0.5 after:w-0.5 after:rounded-full pointer-fine:group-hover/entry:after:bg-foreground/40",
        mode === "start" ? "left-0" : "right-0",
      )}
    />
  );
}
