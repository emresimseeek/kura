import { ArrowLeft, ArrowRight, CalendarCog, ChevronDown, ChevronRight } from "lucide-react";
import { memo, type PointerEvent, type ReactNode } from "react";
import type { Issue, IssueType, Person, Status } from "@/api/types";
import { IconButton } from "@/components/icon-button";
import { IssueTypeIcon } from "@/components/issue-icons";
import { PanelLink } from "@/features/issues";
import { t } from "@/i18n";
import { cn } from "@/lib/utils";
import type { Mode } from "../timeline-model";
import { WorkMark } from "../work-parts";
import { Bar, NowBar } from "./bar";
import {
  barInset,
  barPlace,
  epicHeight,
  headingGround,
  laneClass,
  nameCellClass,
  rowHeight,
} from "./layout";
import type { EpicRow, IssueRow } from "./rows";
import { dayAndMonth, dayNumber, type Span, spanText, type TimeScale } from "./scale";

/** What the rows can do. It stays the same object, so that only rows that change are drawn. */
export interface RowActions {
  fold: (id: string) => void;
  /** Opens the dialog, on a day when one was touched. */
  edit: (issue: Issue, day?: number) => void;
  /** Keeps a row in its place while its dates change. */
  hold: (row: IssueRow) => void;
  grab: (row: IssueRow, mode: Mode, event: PointerEvent) => void;
  /** Points at a day of an issue without dates. */
  aim: (row: IssueRow, day: number | null) => void;
  /** Sets the dates of such an issue, by a click or by drawing the bar. */
  draw: (row: IssueRow, day: number, event: PointerEvent) => void;
  set: (row: IssueRow, day: number) => void;
  goTo: (day: number) => void;
}

interface RowProps {
  index: number;
  count: number;
  top: number;
  writable: boolean;
  /** The text that explains the keys. */
  keysId: string;
  actions: RowActions;
}

const nameClass =
  "-mx-1 min-w-0 truncate rounded-sm px-1 py-1 outline-none hover:underline focus-visible:ring-2 focus-visible:ring-ring";

export const EpicLine = memo(function EpicLine({
  row,
  title,
  type,
  today,
  index,
  count,
  top,
  writable,
  keysId,
  actions,
  children,
}: RowProps & {
  row: EpicRow;
  title: string;
  type: IssueType | undefined;
  today: number;
  /** The numbers in its lane. */
  children: ReactNode;
}) {
  const { epic, works, parent, open } = row;
  const Chevron = open ? ChevronDown : ChevronRight;
  const [done, total] = epic
    ? [epic.child_done_count, epic.child_count]
    : [works.filter(({ group }) => group === "done").length, works.length];
  const due = epic?.due_date ? dayNumber(epic.due_date) : null;
  return (
    <li
      data-index={index}
      data-id={row.id}
      aria-setsize={count}
      aria-posinset={index + 1}
      className="group/row absolute inset-x-0 flex"
      style={{ top, height: epicHeight }}
    >
      <div className={cn(nameCellClass, headingGround, "sticky left-0 z-10")}>
        {parent ? (
          <button
            type="button"
            aria-expanded={open}
            aria-label={
              epic
                ? t("planning.timeline.children", { key: epic.key })
                : t("planning.timeline.childrenOf", { title })
            }
            onClick={() => actions.fold(row.id)}
            className="relative -m-1 rounded-sm p-1 text-muted-foreground outline-none hover:text-foreground focus-visible:ring-2 focus-visible:ring-ring pointer-coarse:after:absolute pointer-coarse:after:-inset-2.5"
          >
            <Chevron aria-hidden="true" className="size-4" />
          </button>
        ) : (
          <span className="w-4 shrink-0" />
        )}
        {type ? (
          <IssueTypeIcon type={type} className="@max-xl:hidden" />
        ) : (
          <span className="w-4 shrink-0 @max-xl:hidden" />
        )}
        {epic ? (
          <PanelLink
            issueKey={epic.key}
            data-part="name"
            title={`${epic.key} ${epic.title}`}
            aria-describedby={writable ? keysId : undefined}
            className={cn(
              nameClass,
              "font-medium",
              epic.resolved_at !== null && "text-muted-foreground",
            )}
          >
            {epic.title}
          </PanelLink>
        ) : (
          // It leads nowhere, but the arrow keys come by.
          <span
            data-part="name"
            tabIndex={-1}
            className={cn(nameClass, "font-medium hover:no-underline")}
          >
            {title}
          </span>
        )}
        <span className="ml-auto flex shrink-0 items-center gap-2 pl-1 text-muted-foreground text-xs tabular-nums @max-xl:hidden">
          {total > 0 && (
            <span className="@max-4xl:hidden">
              <span aria-hidden="true">
                {done}/{total}
              </span>
              <span className="sr-only">{t("planning.progress", { done, total })}</span>
            </span>
          )}
          <DueDay
            due={due}
            late={due !== null && due < today && epic?.resolved_at === null}
            className="w-11"
          />
        </span>
        {epic && writable && <DatesButton issue={epic} onEdit={actions.edit} />}
      </div>
      <div className={cn(laneClass, headingGround, "border-border")}>{children}</div>
    </li>
  );
});

interface IssueLineProps extends RowProps {
  row: IssueRow;
  status: Status | undefined;
  /** Who does it. */
  person: Person | undefined;
  /** Where the bar is now, in pixels, and the days it has while it is moved. */
  left: number;
  right: number;
  span: Span | null;
  dragged: boolean;
  /** The bar is only suggested. */
  suggested: boolean;
  scale: TimeScale;
  /** The side on which the bar is out of view. */
  hidden: "left" | "right" | null;
  /** Too little of it is left in view for its text. */
  cut: boolean;
}

export const IssueLine = memo(function IssueLine(props: IssueLineProps) {
  const { row, index, count, top, status, left, right, span, suggested, scale } = props;
  const { hidden, writable, actions } = props;
  const { issue, work, bar } = row;
  const place = { left, width: right - left, cut: props.cut };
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
      <div className={cn(laneClass, "group-hover/row:bg-muted/50")}>
        {bar === "now" ? (
          <NowBar work={work} status={status} person={props.person} {...place} />
        ) : (
          span &&
          !suggested && (
            <Bar
              work={work}
              status={status}
              dates={spanText(span, scale.today)}
              {...place}
              days={span[1] - span[0] + 1}
              movable={writable}
              dragged={props.dragged}
              keysId={props.keysId}
              onGrab={(mode, event) => actions.grab(row, mode, event)}
            />
          )
        )}
        {bar !== "now" && writable && (!span || suggested) && <EmptyLane {...props} />}
        {hidden && (
          <button
            type="button"
            // The bar comes into view by itself when it gets the focus.
            tabIndex={-1}
            aria-label={t("planning.timeline.find", { key: issue.key })}
            title={span && bar === "dates" ? spanText(span, scale.today) : t("planning.today")}
            onClick={() => actions.goTo(span && bar === "dates" ? span[0] : scale.today)}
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

function NameCell({ row, status, scale: { today }, writable, keysId, actions }: IssueLineProps) {
  const { issue, work } = row;
  const due = issue.due_date ? dayNumber(issue.due_date) : null;
  return (
    <div
      className={cn(
        nameCellClass,
        // Opaque, because the button for the dates lies over the title on the same ground.
        "sticky left-0 z-10 border-b-border/60 bg-background group-hover/row:bg-[color-mix(in_oklab,var(--muted)_50%,var(--background))]",
      )}
    >
      {/* Below the title of the epic. A phone has no room for the step. */}
      <span className="w-4 shrink-0 @max-xl:hidden" />
      <WorkMark work={work} status={status} />
      <PanelLink
        issueKey={issue.key}
        data-part="name"
        title={`${issue.key} ${issue.title}`}
        aria-describedby={writable ? keysId : undefined}
        className={nameClass}
      >
        {issue.title}
      </PanelLink>
      {due !== null && due !== today && (
        <DueDay due={due} late={work.overdue} className="ml-auto pl-1 @max-xl:hidden" />
      )}
      {writable && (
        <DatesButton
          issue={issue}
          onEdit={(own) => {
            actions.hold(row);
            actions.edit(own);
          }}
        />
      )}
    </div>
  );
}

function DueDay({
  due,
  late,
  className,
}: {
  due: number | null;
  late: boolean;
  className: string;
}) {
  return (
    <span
      className={cn(
        "shrink-0 whitespace-nowrap text-right text-xs tabular-nums",
        late ? "text-destructive" : "text-muted-foreground",
        className,
      )}
    >
      {due !== null && dayAndMonth(due)}
    </span>
  );
}

/** Lies over the due date, which it changes, or over the end of the title. */
function DatesButton({ issue, onEdit }: { issue: Issue; onEdit: (issue: Issue) => void }) {
  return (
    <span className="absolute inset-y-0 right-[11px] flex min-w-13 items-center justify-end bg-inherit opacity-0 focus-within:opacity-100 group-hover/row:opacity-100 @max-xl:hidden pointer-coarse:hidden">
      <IconButton
        label={t("planning.dates.title", { key: issue.key })}
        size="icon-xs"
        edge="end"
        onClick={() => onEdit(issue)}
      >
        <CalendarCog aria-hidden="true" />
      </IconButton>
    </span>
  );
}

/** The days of an issue without dates. A mouse sets them here, a finger asks for them. */
function EmptyLane({ row, span, left, right, scale, actions }: IssueLineProps) {
  const dayUnder = (event: { clientX: number; currentTarget: Element }) =>
    Math.floor(scale.dayAt(event.clientX - event.currentTarget.getBoundingClientRect().left));
  return (
    <>
      {span && (
        <span
          className="pointer-events-none absolute rounded-md border border-muted-foreground border-dashed bg-background/60"
          style={{ left, width: right - left, top: barInset, bottom: barInset }}
        />
      )}
      <button
        type="button"
        // The keys have the button beside the title.
        tabIndex={-1}
        aria-label={t("planning.dates.title", { key: row.issue.key })}
        className="absolute inset-0 cursor-cell rounded-none outline-none"
        onPointerMove={(event) => {
          if (event.pointerType !== "touch" && event.buttons === 0) {
            actions.aim(row, dayUnder(event));
          }
        }}
        onPointerLeave={(event) => event.buttons === 0 && actions.aim(row, null)}
        onPointerDown={(event) => {
          if (event.pointerType !== "touch") actions.draw(row, dayUnder(event), event);
        }}
        onClick={(event) => {
          const { pointerType } = event.nativeEvent as globalThis.PointerEvent;
          if (pointerType === "touch") {
            actions.hold(row);
            actions.edit(row.issue, dayUnder(event));
          } else actions.set(row, dayUnder(event));
        }}
      />
    </>
  );
}

/** Where the bar of an issue is, in pixels. */
export function barAt(scale: TimeScale, row: IssueRow, span: Span | null, now: Span) {
  if (row.bar === "now") return barPlace(scale, now[0], now[1]);
  return span ? barPlace(scale, span[0], span[1] + 1) : { left: 0, right: 0 };
}
