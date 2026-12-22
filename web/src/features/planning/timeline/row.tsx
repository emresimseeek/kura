import { ArrowLeft, ArrowRight, CalendarCog, ChevronDown, ChevronRight } from "lucide-react";
import { type CSSProperties, memo, type PointerEvent } from "react";
import type { IssueType, Person, Status } from "@/api/types";
import { IconButton } from "@/components/icon-button";
import { IssueTypeIcon, StatusIcon } from "@/components/issue-icons";
import { PanelLink } from "@/features/issues";
import { t } from "@/i18n";
import { cn } from "@/lib/utils";
import type { Mode } from "../timeline-model";
import { Bar } from "./bar";
import { rowHeight } from "./layout";
import type { IssueRow } from "./rows";
import { dayAndMonth, type Span, spanText } from "./scale";

/** What the rows can do. It stays the same object, so that only rows that change are drawn. */
export interface RowActions {
  fold: (id: string) => void;
  /** Opens the dialog, on a day when one was touched. */
  edit: (row: IssueRow, day?: number) => void;
  grab: (row: IssueRow, mode: Mode, event: PointerEvent) => void;
  shift: (row: IssueRow, mode: Mode, by: number) => void;
  /** Points at a day of an issue without dates. */
  aim: (row: IssueRow, day: number | null) => void;
  /** Sets the dates of such an issue, by a click or by drawing the bar. */
  draw: (row: IssueRow, day: number, event: PointerEvent) => void;
  set: (row: IssueRow, day: number) => void;
  goTo: (day: number) => void;
}

interface TimelineRowProps {
  row: IssueRow;
  index: number;
  count: number;
  top: number;
  /** Some row can be folded, so all titles leave room for the arrow. */
  nested: boolean;
  type: IssueType | undefined;
  status: Status | undefined;
  /** Who does it. */
  person: Person | undefined;
  /** Where the bar is now, while it is moved or before it is set. */
  span: Span | null;
  dragged: boolean;
  /** The bar is only suggested. */
  suggested: boolean;
  from: number;
  dayWidth: number;
  today: number;
  /** The side on which the bar is out of view. */
  hidden: "left" | "right" | null;
  writable: boolean;
  keysId: string;
  actions: RowActions;
}

export const TimelineRow = memo(function TimelineRow(props: TimelineRowProps) {
  const { row, index, count, top, status, span, from, dayWidth, today, writable } = props;
  const { dragged, suggested, hidden, actions } = props;
  const { issue } = row;
  const own = span !== null && !suggested;

  return (
    <li
      data-index={index}
      data-id={issue.id}
      aria-setsize={count}
      aria-posinset={index + 1}
      className="group/row absolute inset-x-0 flex"
      style={{ top, height: rowHeight }}
    >
      <NameCell {...props} />
      <div
        className={cn(
          "relative flex min-w-0 flex-1 border-border/60 border-b group-hover/row:bg-muted/50",
          row.parent && "bg-foreground/4",
        )}
      >
        {own && (
          <Bar
            issue={issue}
            status={status}
            span={span}
            dates={spanText(span, today)}
            left={(span[0] - from) * dayWidth}
            width={(span[1] - span[0] + 1) * dayWidth}
            days={span[1] - span[0] + 1}
            person={props.person}
            movable={writable && !row.derived}
            late={!row.derived && issue.resolved_at === null && span[1] < today}
            dragged={dragged}
            keysId={props.keysId}
            onGrab={(mode, event) => actions.grab(row, mode, event)}
            onShift={(mode, by) => actions.shift(row, mode, by)}
          />
        )}
        {!own && writable && <EmptyLane {...props} />}
        {own && hidden && (
          <button
            type="button"
            // The bar comes into view by itself when it gets the focus.
            tabIndex={-1}
            aria-label={t("planning.timeline.find", { key: issue.key })}
            title={spanText(span, today)}
            onClick={() => actions.goTo(span[0])}
            className={cn(
              "sticky z-[4] my-auto flex size-6 shrink-0 items-center justify-center rounded-md border border-transparent text-muted-foreground outline-none hover:text-foreground focus-visible:ring-2 focus-visible:ring-ring group-hover/row:border-border group-hover/row:bg-background",
              hidden === "left" ? "left-[calc(var(--names)+0.5rem)]" : "right-2 ml-auto",
            )}
          >
            {hidden === "left" ? (
              <ArrowLeft aria-hidden="true" className="size-3.5" />
            ) : (
              <ArrowRight aria-hidden="true" className="size-3.5" />
            )}
          </button>
        )}
      </div>
    </li>
  );
});

function NameCell({ row, nested, type, status, today, writable, actions }: TimelineRowProps) {
  const { issue, depth, parent, open, span } = row;
  const late = !row.derived && issue.resolved_at === null && span !== null && span[1] < today;
  return (
    <div
      className={cn(
        "sticky left-0 z-10 flex w-(--names) shrink-0 items-center gap-2 border-b pr-3 pl-(--gutter) group-hover/row:bg-muted/50",
        parent && "bg-foreground/4",
      )}
    >
      {type && <IssueTypeIcon type={type} className="@max-xl:hidden" />}
      <span className="w-[calc((var(--key)+0.5)*1ch)] shrink-0 whitespace-nowrap text-muted-foreground text-xs tabular-nums @max-2xl:hidden">
        {issue.key}
      </span>
      {/* Only the title is indented, so that icons and keys stay in their columns. */}
      <span
        className="flex min-w-0 flex-1 items-center gap-2 pl-[calc(var(--depth)*1rem)]"
        style={{ "--depth": Math.min(depth, 4) } as CSSProperties}
      >
        {parent ? (
          <button
            type="button"
            aria-expanded={open}
            aria-label={t("planning.timeline.children", { key: issue.key })}
            onClick={() => actions.fold(issue.id)}
            className="-m-1 rounded-sm p-1 text-muted-foreground outline-none hover:text-foreground focus-visible:ring-2 focus-visible:ring-ring"
          >
            {open ? (
              <ChevronDown aria-hidden="true" className="size-4" />
            ) : (
              <ChevronRight aria-hidden="true" className="size-4" />
            )}
          </button>
        ) : (
          // Without the key before it an empty place would open the line.
          nested && <span className="w-4 shrink-0 @max-2xl:hidden" />
        )}
        <PanelLink
          issueKey={issue.key}
          data-part="name"
          title={issue.title}
          className={cn(
            "min-w-0 truncate rounded-sm py-1 outline-none hover:underline focus-visible:ring-2 focus-visible:ring-ring",
            parent && "font-medium",
            issue.resolved_at && "text-muted-foreground",
          )}
        >
          {issue.title}
        </PanelLink>
      </span>
      {issue.child_count > 0 && (
        <span className="shrink-0 text-muted-foreground text-xs tabular-nums @max-xl:hidden">
          <span aria-hidden="true">
            {issue.child_done_count}/{issue.child_count}
          </span>
          <span className="sr-only">
            {t("planning.progress", { done: issue.child_done_count, total: issue.child_count })}
          </span>
        </span>
      )}
      {status && <StatusIcon status={status} className="size-3.5 @max-xl:hidden" />}
      <span className="relative flex w-16 shrink-0 items-center justify-end @max-xl:hidden">
        <span
          className={cn(
            "text-xs tabular-nums",
            late ? "font-medium text-destructive" : "text-muted-foreground",
            writable &&
              "pointer-fine:group-focus-within/row:opacity-0 pointer-fine:group-hover/row:opacity-0",
          )}
        >
          {span ? dayAndMonth(span[1]) : "–"}
        </span>
        {writable && (
          // Takes the place of the date, which it changes.
          <span className="absolute right-0 opacity-0 group-focus-within/row:opacity-100 group-hover/row:opacity-100 pointer-coarse:hidden">
            <IconButton
              label={t("planning.dates.title", { key: issue.key })}
              size="icon-xs"
              edge="end"
              onClick={() => actions.edit(row)}
            >
              <CalendarCog aria-hidden="true" />
            </IconButton>
          </span>
        )}
      </span>
    </div>
  );
}

/** The days of an issue without dates. A mouse sets them here, a finger asks for them. */
function EmptyLane({ row, span, from, dayWidth, actions }: TimelineRowProps) {
  const dayAt = (event: { clientX: number; currentTarget: Element }) =>
    from +
    Math.floor((event.clientX - event.currentTarget.getBoundingClientRect().left) / dayWidth);
  return (
    <>
      {span && (
        <span
          className="pointer-events-none absolute inset-y-1 rounded-md border border-muted-foreground border-dashed bg-background/60"
          style={{
            left: (span[0] - from) * dayWidth,
            width: (span[1] - span[0] + 1) * dayWidth,
          }}
        />
      )}
      <button
        type="button"
        // The keys have the button beside the title.
        tabIndex={-1}
        aria-label={t("planning.dates.title", { key: row.issue.key })}
        className="absolute inset-0 cursor-cell rounded-none outline-none"
        onPointerMove={(event) => {
          if (event.pointerType !== "touch" && event.buttons === 0) actions.aim(row, dayAt(event));
        }}
        onPointerLeave={(event) => event.buttons === 0 && actions.aim(row, null)}
        onPointerDown={(event) => {
          if (event.pointerType !== "touch") actions.draw(row, dayAt(event), event);
        }}
        onClick={(event) => {
          const { pointerType } = event.nativeEvent as globalThis.PointerEvent;
          if (pointerType === "touch") actions.edit(row, dayAt(event));
          else actions.set(row, dayAt(event));
        }}
      />
    </>
  );
}
