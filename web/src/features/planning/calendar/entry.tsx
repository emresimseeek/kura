import { useDraggable } from "@dnd-kit/core";
import { CircleAlert } from "lucide-react";
import type { KeyboardEvent, ReactNode, RefObject } from "react";
import type { Issue, Person, Status } from "@/api/types";
import { PriorityIcon, StatusIcon } from "@/components/issue-icons";
import { UserAvatar } from "@/components/user-avatar";
import { openIssue } from "@/features/issues";
import { t } from "@/i18n";
import { formatDay } from "@/lib/format";
import { cn } from "@/lib/utils";
import { type Bar, daySpan } from "../calendar-model";
import { avatarOnStatus, iconOnStatus, statusSurface, statusTint } from "../status-surface";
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

const surface =
  "text-left text-xs outline-none focus-visible:ring-2 focus-visible:ring-ring focus-visible:ring-inset";

/** Key and dates step back behind the title, but not further than the text of finished issues. */
const detailClass = (issue: Issue) =>
  cn("shrink-0 tabular-nums", issue.resolved_at === null && "opacity-80");

function OverdueMark({ short }: { short?: boolean }) {
  return (
    <span
      aria-hidden="true"
      className={cn(
        "flex h-4 shrink-0 items-center gap-1 rounded-sm bg-background px-0.5 text-destructive",
        !short && "@min-[16rem]:px-1",
      )}
    >
      <CircleAlert className="size-3" />
      {!short && <span className="@max-[16rem]:hidden">{t("issues.mark.overdue")}</span>}
    </span>
  );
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
      style: statusTint(context.status(issue)),
    },
  };
}

const heights = { low: "h-4.5", usual: "h-5.5", large: "h-7 px-1.5" };
/** What goes on from an earlier week has no gap before it, so its icon stands with the others. */
const indents = { low: "pl-2", usual: "pl-2", large: "pl-2.5" };

interface BarProps {
  bar: Bar;
  /** The first day of its week. */
  week: string;
  /** The week is the first one on screen. */
  first: boolean;
  /** Rows of the grid above the first bar. */
  above: number;
  size: keyof typeof heights;
  /** Who does it stands on the bar, unless the row says it already. */
  person?: boolean;
  context: EntryContext;
}

/** One line across the days of an issue. */
export function EntryBar({ bar, week, first, above, size, person = true, context }: BarProps) {
  const { issue, lane, from, to, before, after } = bar;
  const { isDragging, props } = useEntry(issue, `move:${week}:${from}`, context);
  const status = context.status(issue);
  const assignee = person ? context.user(issue.assignee_id) : undefined;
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
            statusSurface(issue),
            "flex w-full min-w-0 items-center gap-1.5 rounded-sm px-1",
            heights[size],
            before && cn("rounded-l-none", indents[size]),
            after && "rounded-r-none pr-2",
            context.writable && "touch-manipulation active:cursor-grabbing",
            isDragging && "opacity-40",
          )}
        >
          {status && (
            <StatusIcon status={status} decorative className={cn(iconOnStatus, "size-3.5")} />
          )}
          <span className="min-w-0 flex-1 truncate">{issue.title}</span>
          {!after && isOverdue(issue, context.today) && <OverdueMark />}
          {/* A week has room for what is urgent. The others say it on the issue itself. */}
          {size === "large" && (issue.priority === "urgent" || issue.priority === "high") && (
            <PriorityIcon
              priority={issue.priority}
              decorative
              className={cn(
                "size-3.5",
                issue.priority === "high" && "text-inherit!",
                // The title needs what is left beside the mark of an overdue one.
                isOverdue(issue, context.today) ? "@max-[10rem]:hidden" : "@max-[6rem]:hidden",
              )}
            />
          )}
          <span className={cn(detailClass(issue), "@max-[14rem]:hidden")}>{issue.key}</span>
          {assignee && (
            <UserAvatar
              user={assignee}
              size="xs"
              decorative
              className={cn(avatarOnStatus, "@max-[6rem]:hidden")}
            />
          )}
        </button>
        {context.writable && !before && <Handle issue={issue} mode="start" day={start} />}
        {context.writable && !after && <Handle issue={issue} mode="end" day={end} />}
      </div>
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
  const assignee = context.user(issue.assignee_id);
  return (
    <button
      {...props}
      className={cn(
        surface,
        statusSurface(issue),
        "flex h-10 w-full min-w-0 items-center gap-2 rounded-md px-3 text-sm",
        context.writable && "touch-manipulation",
        isDragging && "opacity-40",
      )}
    >
      {status && <StatusIcon status={status} decorative className={iconOnStatus} />}
      <span className="min-w-0 flex-1 truncate">{issue.title}</span>
      {isOverdue(issue, context.today) && <OverdueMark short />}
      <span className={cn(detailClass(issue), "text-xs")}>{detail ?? issue.key}</span>
      {assignee && <UserAvatar user={assignee} size="sm" decorative className={avatarOnStatus} />}
    </button>
  );
}

/** What follows the pointer. It is as large as what was taken. */
export function DraggedEntry({ issue, status }: { issue: Issue; status: Status | undefined }) {
  return (
    <div
      className={cn(
        surface,
        statusSurface(issue),
        "flex h-7 w-full cursor-grabbing items-center gap-1.5 rounded-sm px-1.5 shadow-md",
      )}
      style={statusTint(status)}
    >
      {status && <StatusIcon status={status} decorative className={cn(iconOnStatus, "size-3.5")} />}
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
