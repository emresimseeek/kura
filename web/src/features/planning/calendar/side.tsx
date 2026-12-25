import { useDraggable } from "@dnd-kit/core";
import { useVirtualizer } from "@tanstack/react-virtual";
import { CalendarPlus } from "lucide-react";
import { useEffect, useRef, useState } from "react";
import type { Issue, Status } from "@/api/types";
import { IconButton } from "@/components/icon-button";
import { StatusIcon } from "@/components/issue-icons";
import { Calendar } from "@/components/ui/calendar";
import { openIssue } from "@/features/issues";
import { t } from "@/i18n";
import { formatNumber, parseDay } from "@/lib/format";
import { cn } from "@/lib/utils";
import { dayPickerProps } from "./day-picker";
import type { DragData } from "./entry";

const turn =
  "flex size-7 items-center justify-center rounded-md outline-none hover:bg-muted hover:text-foreground focus-visible:ring-2 focus-visible:ring-ring";

/** A small month to jump to a day. It follows the calendar, and turns its pages by itself too. */
export function SmallMonth({
  day,
  ...rest
}: {
  /** The day the calendar is at. */
  day: string;
} & Parameters<typeof dayPickerProps>[0]) {
  const [month, setMonth] = useState(() => parseDay(day));
  useEffect(() => setMonth(parseDay(day)), [day]);
  return (
    <Calendar
      {...dayPickerProps(rest)}
      month={month}
      onMonthChange={setMonth}
      className="w-full p-0"
      classNames={{
        month: "flex w-full flex-col gap-2",
        month_caption: "flex h-8 items-center",
        caption_label: "font-medium text-sm",
        nav: "absolute -right-1.5 top-0 z-10 flex h-8 items-center text-muted-foreground",
        week: "mt-0.5 flex w-full",
        day: "group/day relative flex-1 p-0 text-center",
        today: "",
        button_previous: turn,
        button_next: turn,
      }}
    />
  );
}

/** The list on top of the calendar is for phones, whose rows are higher. */
const rowHeights = { beside: 32, above: 44 };

/** The open issues without a date, to be dragged onto a day or given one with the button. */
export function Undated({
  issues,
  filtered,
  status,
  writable,
  draggable,
  onPlan,
}: {
  issues: Issue[];
  /** Only some of all issues are looked at, so an empty list says nothing about the others. */
  filtered: boolean;
  status: (issue: Issue) => Status | undefined;
  writable: boolean;
  /** Off where the list lies above the calendar. */
  draggable: boolean;
  onPlan: (issue: Issue) => void;
}) {
  const scroller = useRef<HTMLDivElement>(null);
  const virtual = useVirtualizer({
    count: issues.length,
    getScrollElement: () => scroller.current,
    estimateSize: () => rowHeights[draggable ? "beside" : "above"],
    getItemKey: (index) => issues[index]?.id ?? index,
    overscan: 10,
  });
  return (
    <section className="flex min-h-0 flex-1 flex-col">
      <h2 className="flex h-9 shrink-0 items-center gap-2 font-medium">
        {t("planning.calendar.undated")}
        <span className="font-normal text-muted-foreground text-xs tabular-nums">
          {formatNumber(issues.length)}
        </span>
      </h2>
      {issues.length === 0 || writable ? (
        <p className="shrink-0 pb-2 text-muted-foreground text-xs">
          {t(
            issues.length === 0
              ? filtered
                ? "planning.calendar.nothingFound"
                : "planning.calendar.allDated"
              : draggable
                ? "planning.calendar.dragHint"
                : "planning.calendar.planHint",
          )}
        </p>
      ) : null}
      <div ref={scroller} className="-mx-2 min-h-0 flex-1 overflow-y-auto overscroll-contain">
        <ul
          aria-label={t("planning.calendar.undated")}
          className="relative"
          style={{ height: virtual.getTotalSize() }}
        >
          {virtual.getVirtualItems().map((row) => {
            const issue = issues[row.index] as Issue;
            return (
              <li
                key={row.key}
                aria-setsize={issues.length}
                aria-posinset={row.index + 1}
                className="absolute inset-x-0 top-0"
                style={{ transform: `translateY(${row.start}px)` }}
              >
                <UndatedRow
                  issue={issue}
                  status={status(issue)}
                  writable={writable}
                  draggable={writable && draggable}
                  tall={!draggable}
                  onPlan={onPlan}
                />
              </li>
            );
          })}
        </ul>
      </div>
    </section>
  );
}

function UndatedRow({
  issue,
  status,
  writable,
  draggable,
  tall,
  onPlan,
}: {
  issue: Issue;
  status: Status | undefined;
  tall: boolean;
  writable: boolean;
  draggable: boolean;
  onPlan: (issue: Issue) => void;
}) {
  const dragId = `${issue.id}:undated`;
  const { setNodeRef, listeners, isDragging } = useDraggable({
    id: dragId,
    data: { issue, mode: "move" } satisfies DragData,
    disabled: !draggable,
  });
  return (
    <div
      className={cn(
        "group/undated flex min-w-0 items-center rounded-md hover:bg-muted",
        tall ? "h-11" : "h-8",
        isDragging && "opacity-40",
      )}
    >
      <button
        type="button"
        ref={setNodeRef}
        data-drag-id={dragId}
        data-start={issue.start_date ?? ""}
        data-due={issue.due_date ?? ""}
        {...listeners}
        title={`${issue.key} ${issue.title}`}
        onClick={() => openIssue(issue.key)}
        className={cn(
          "flex h-full min-w-0 flex-1 items-center gap-2 rounded-md px-2 text-left outline-none focus-visible:ring-2 focus-visible:ring-ring focus-visible:ring-inset",
          draggable && "cursor-grab touch-manipulation active:cursor-grabbing",
        )}
      >
        {status && <StatusIcon status={status} />}
        <span className="sr-only">{issue.key}</span>
        <span className="min-w-0 flex-1 truncate">{issue.title}</span>
      </button>
      {writable && (
        <IconButton
          label={t("planning.calendar.plan", { key: issue.key })}
          className="mr-0.5 text-muted-foreground pointer-fine:hidden pointer-fine:group-focus-within/undated:inline-flex pointer-fine:group-hover/undated:inline-flex"
          onClick={() => onPlan(issue)}
        >
          <CalendarPlus aria-hidden="true" />
        </IconButton>
      )}
    </div>
  );
}
