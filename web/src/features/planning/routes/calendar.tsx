import {
  DndContext,
  type DragStartEvent,
  MouseSensor,
  pointerWithin,
  TouchSensor,
  useDraggable,
  useDroppable,
  useSensor,
  useSensors,
} from "@dnd-kit/core";
import {
  addDays,
  addMonths,
  differenceInCalendarDays,
  endOfMonth,
  endOfWeek,
  startOfMonth,
  startOfWeek,
} from "date-fns";
import { CalendarDays, ChevronLeft, ChevronRight } from "lucide-react";
import { type KeyboardEvent, type RefObject, useEffect, useId, useRef, useState } from "react";
import { useIssues, useUpdateIssue } from "@/api/issues";
import { canWriteProject } from "@/api/projects";
import type { Issue, Status } from "@/api/types";
import { EmptyState } from "@/components/empty-state";
import { ErrorState } from "@/components/error-state";
import { IconButton } from "@/components/icon-button";
import { StatusIcon } from "@/components/issue-icons";
import { ScrollArea, ViewLine } from "@/components/layout";
import { ListSkeleton } from "@/components/skeletons";
import { Button } from "@/components/ui/button";
import { ToggleGroup, ToggleGroupItem } from "@/components/ui/toggle-group";
import {
  CutOffNotice,
  hasFilters,
  IssueToolbar,
  openIssue,
  useIssueFilters,
} from "@/features/issues";
import { calendarQuery } from "@/features/issues/views";
import { TopBar, useProject, useWorkspace } from "@/features/shell";
import { useToday } from "@/hooks/use-today";
import { useWeekStart } from "@/hooks/use-week-start";
import { getLocale, t } from "@/i18n";
import { formatDay, parseDay, toDay } from "@/lib/format";
import { persisted } from "@/lib/persisted";
import { cn } from "@/lib/utils";
import { type Bar, daySpan, weekBars } from "../calendar-model";
import type { DateChange } from "../dates-dialog";
import { type Mode, shifted } from "../timeline-model";

type View = "month" | "week";
const storedView = persisted<string>("calendar-view", "");
/** A month does not fit on a phone, so a week comes first there. */
const small = window.matchMedia("(width < 40rem)").matches;
/** How many bars a day of the month shows before "show more". */
const limit = 3;
const steps: Record<string, number> = { ArrowLeft: -1, ArrowRight: 1, ArrowUp: -7, ArrowDown: 7 };

interface Drag {
  issue: Issue;
  mode: Mode;
  /** The day the pointer was on when the drag began. */
  origin: string | undefined;
}

const daysBetween = (from: string, to: string) =>
  differenceInCalendarDays(parseDay(to), parseDay(from));

/** The dates after dropping on a day, or null when nothing would change. */
function dropped({ issue, mode, origin }: Drag, day: string): DateChange | null {
  const span = daySpan(issue);
  // An issue without dates gets the day as its due date.
  if (!span) return { id: issue.id, due_date: day };
  const anchor = mode === "start" ? span[0] : mode === "end" ? span[1] : (origin ?? span[1]);
  const by = daysBetween(anchor, day);
  return by === 0 ? null : shifted(issue, mode, by);
}

/** The day under the pointer where a drag began. Bars lie above the days they cover. */
function dayUnder({ activatorEvent }: DragStartEvent): string | undefined {
  const point =
    activatorEvent instanceof MouseEvent
      ? activatorEvent
      : (activatorEvent as TouchEvent).touches?.[0];
  if (!point) return undefined;
  return document
    .elementsFromPoint(point.clientX, point.clientY)
    .map((element) => element.getAttribute("data-day"))
    .find((day) => day !== null);
}

const rangeText = (start: string, end: string) =>
  start === end ? formatDay(start) : `${formatDay(start)} – ${formatDay(end)}`;

export default function CalendarRoute() {
  const workspace = useWorkspace();
  const project = useProject();
  const view: View = (storedView.use() || (small ? "week" : "month")) === "week" ? "week" : "month";
  const weekStartsOn = useWeekStart();
  const today = useToday();
  const [cursor, setCursor] = useState(() => new Date());
  const [announcement, setAnnouncement] = useState("");
  const [expanded, setExpanded] = useState<ReadonlySet<string>>(new Set());
  // The issue moved last by keyboard stays visible even below the limit.
  const [pinned, setPinned] = useState<string>();
  const [drag, setDrag] = useState<Drag | null>(null);
  const [over, setOver] = useState<string>();
  const focusNext = useRef<string | null>(null);
  const scroller = useRef<HTMLDivElement>(null);
  const keysId = useId();
  const { filters, setFilters } = useIssueFilters();
  const issues = useIssues(workspace.id, calendarQuery(project, filters));
  const reschedule = useUpdateIssue();
  // A finger scrolls the page, and drags only after it rests on a bar.
  const sensors = useSensors(
    useSensor(MouseSensor, { activationConstraint: { distance: 4 } }),
    useSensor(TouchSensor, { activationConstraint: { delay: 250, tolerance: 8 } }),
  );
  const writable = canWriteProject(project);

  const week = { weekStartsOn };
  const first = startOfWeek(view === "month" ? startOfMonth(cursor) : cursor, week);
  const last = endOfWeek(view === "month" ? endOfMonth(cursor) : cursor, week);
  const days = Array.from({ length: differenceInCalendarDays(last, first) + 1 }, (_, index) =>
    addDays(first, index),
  );
  const weeks = Array.from({ length: days.length / 7 }, (_, index) =>
    days.slice(index * 7, index * 7 + 7),
  );
  const items = issues.data?.items ?? [];

  // Where the days need more room than there is, today comes into view.
  const loaded = issues.data !== undefined;
  // biome-ignore lint/correctness/useExhaustiveDependencies: another week or month starts again
  useEffect(() => {
    const box = scroller.current;
    const day = box?.querySelector<HTMLElement>(`[data-day="${today}"]`);
    if (box) box.scrollLeft = day ? day.offsetLeft + (day.offsetWidth - box.clientWidth) / 2 : 0;
  }, [loaded, view, cursor, today]);

  const undated = items.filter((item) => !daySpan(item) && item.resolved_at === null);

  // Where the dragged bar would end up.
  const change = drag && over ? dropped(drag, over) : null;
  const preview = drag && change ? daySpan({ ...drag.issue, ...change }) : null;

  const save = (issue: Issue, next: DateChange) => {
    const span = daySpan({ ...issue, ...next });
    if (!writable || !span) return;
    reschedule.mutate(next);
    setAnnouncement(
      t("planning.calendar.moved", { key: issue.key, date: rangeText(span[0], span[1]) }),
    );
  };

  const onKeyDown = (event: KeyboardEvent, issue: Issue) => {
    const step = steps[event.key];
    if (!event.shiftKey || event.metaKey || step === undefined || !writable) return;
    if (!daySpan(issue)) return;
    event.preventDefault();
    const mode: Mode = event.altKey ? "end" : event.ctrlKey ? "start" : "move";
    const next = shifted(issue, mode, step);
    const span = daySpan({ ...issue, ...next });
    if (!span) return;
    const changed = parseDay(mode === "end" ? span[1] : span[0]);
    focusNext.current = `${issue.id}:${span[0]}:${span[1]}`;
    setPinned(issue.id);
    // The view follows an issue that leaves it, so the focus is not lost.
    const gone =
      view === "month"
        ? changed.getMonth() !== cursor.getMonth()
        : changed < first || changed > last;
    if (gone) setCursor(changed);
    save(issue, next);
  };

  const shared = {
    writable,
    keysId,
    statuses: project.statuses,
    onKeyDown,
    focus: focusNext,
  };

  const shift = (amount: number) =>
    setCursor(view === "month" ? addMonths(cursor, amount) : addDays(cursor, amount * 7));
  const year = last.getFullYear() === parseDay(today).getFullYear() ? undefined : "numeric";
  const heading = (month: "long" | "short") =>
    view === "month"
      ? cursor.toLocaleDateString(getLocale(), { month, year: "numeric" })
      : new Intl.DateTimeFormat(getLocale(), { month, day: "numeric", year }).formatRange(
          first,
          last,
        );

  return (
    <>
      <TopBar title={t("common.nav.calendar")} />
      <IssueToolbar
        workspaceId={workspace.id}
        projectId={project.id}
        filters={filters}
        onChange={setFilters}
      />
      <ViewLine
        end={
          <ToggleGroup
            type="single"
            variant="outline"
            size="sm"
            spacing={0}
            value={view}
            onValueChange={(next) => next && storedView.set(next)}
            aria-label={t("planning.calendar.view")}
          >
            <ToggleGroupItem value="month">{t("planning.calendar.month")}</ToggleGroupItem>
            <ToggleGroupItem value="week">{t("planning.calendar.week")}</ToggleGroupItem>
          </ToggleGroup>
        }
      >
        <div className="flex min-w-0 flex-1 items-center gap-1">
          <IconButton
            edge="start"
            label={t("planning.calendar.previous")}
            onClick={() => shift(-1)}
          >
            <ChevronLeft aria-hidden="true" />
          </IconButton>
          <Button variant="ghost" size="sm" onClick={() => setCursor(parseDay(today))}>
            {t("planning.today")}
          </Button>
          <IconButton label={t("planning.calendar.next")} onClick={() => shift(1)}>
            <ChevronRight aria-hidden="true" />
          </IconButton>
          <h2 className="ml-1 min-w-0 truncate font-medium tabular-nums" aria-live="polite">
            <span className="@max-xl:hidden">{heading("long")}</span>
            <span className="@xl:hidden">{heading("short")}</span>
          </h2>
        </div>
      </ViewLine>
      <p className="sr-only" aria-live="polite">
        {announcement}
      </p>
      {writable && (
        <p id={keysId} hidden>
          {t("planning.dates.keys")}
        </p>
      )}
      <CutOffNotice list={issues.data} />
      <ScrollArea className="pb-(--gutter)">
        {issues.isPending && <ListSkeleton />}
        {issues.isError && (
          <ErrorState error={issues.error} onRetry={() => void issues.refetch()} />
        )}
        {issues.data && (
          <DndContext
            sensors={sensors}
            collisionDetection={pointerWithin}
            onDragStart={(event) => {
              const data = event.active.data.current as { issueId: string; mode: Mode };
              const issue = items.find((item) => item.id === data.issueId);
              if (issue) setDrag({ issue, mode: data.mode, origin: dayUnder(event) });
            }}
            onDragOver={(event) => setOver(event.over ? String(event.over.id) : undefined)}
            onDragCancel={() => setDrag(null)}
            onDragEnd={(event) => {
              const next = drag && event.over ? dropped(drag, String(event.over.id)) : null;
              if (drag && next) save(drag.issue, next);
              setDrag(null);
              setOver(undefined);
            }}
          >
            {items.length === 0 && (
              <EmptyState
                icon={CalendarDays}
                title={t("planning.calendar.emptyTitle")}
                description={t("planning.calendar.emptyDescription")}
                action={
                  hasFilters(filters) && (
                    <Button variant="outline" onClick={() => setFilters({})}>
                      {t("planning.clearFilters")}
                    </Button>
                  )
                }
              />
            )}
            {/* Relative, so hidden texts scroll along and do not widen the page. */}
            <div
              ref={scroller}
              className="relative mx-(--gutter) mt-(--gutter) overflow-x-auto rounded-lg border"
            >
              <div className="min-w-2xl">
                <div className="grid grid-cols-7">
                  {days.slice(0, 7).map((day) => (
                    <div
                      key={day.getDay()}
                      className="border-b px-2 py-1 text-muted-foreground text-xs"
                    >
                      {day.toLocaleDateString(getLocale(), { weekday: "short" })}
                    </div>
                  ))}
                </div>
                {weeks.map((weekDays) => {
                  const keys = weekDays.map(toDay);
                  const id = keys[0] as string;
                  return (
                    <Week
                      key={id}
                      days={weekDays}
                      bars={weekBars(items, keys)}
                      month={view === "month" ? cursor.getMonth() : undefined}
                      today={today}
                      preview={preview}
                      expanded={expanded.has(id)}
                      pinned={pinned}
                      first={id === toDay(first)}
                      onToggle={() => {
                        const next = new Set(expanded);
                        if (!next.delete(id)) next.add(id);
                        setPinned(undefined);
                        setExpanded(next);
                      }}
                      {...shared}
                    />
                  );
                })}
              </div>
            </div>
            {undated.length > 0 && (
              <section className="px-(--gutter) pt-(--gutter)">
                <h2 className="mb-2 font-medium">
                  {t("planning.calendar.noDue", { count: undated.length })}
                </h2>
                <div className="grid max-h-60 gap-1 overflow-auto @xl:grid-cols-3 @4xl:grid-cols-4">
                  {undated.map((issue) => (
                    <Undated key={issue.id} issue={issue} {...shared} />
                  ))}
                </div>
              </section>
            )}
          </DndContext>
        )}
      </ScrollArea>
    </>
  );
}

interface Shared {
  writable: boolean;
  /** The text that explains the keys of a bar. */
  keysId: string;
  statuses: Status[];
  onKeyDown: (event: KeyboardEvent, issue: Issue) => void;
  /** The bar that takes the focus when it appears: ID, first and last day. */
  focus: RefObject<string | null>;
}

function Week({
  days,
  bars,
  month,
  today,
  preview,
  expanded,
  pinned,
  first,
  onToggle,
  ...shared
}: Shared & {
  days: Date[];
  bars: Bar[];
  /** The month that is shown, or undefined in the week view, which has no limit. */
  month: number | undefined;
  today: string;
  preview: [string, string] | null;
  expanded: boolean;
  pinned: string | undefined;
  first: boolean;
  onToggle: () => void;
}) {
  const lanes = Math.max(0, ...bars.map((bar) => bar.lane + 1));
  const over = month !== undefined && lanes > limit;
  const open = !over || expanded || bars.some((b) => b.issue.id === pinned && b.lane >= limit);
  const shown = open ? bars : bars.filter((bar) => bar.lane < limit);
  const rows = open ? lanes : limit;
  return (
    <div
      className={cn(
        "grid grid-cols-7 gap-y-1 last:*:data-day:border-b-0",
        month === undefined ? "min-h-96" : "min-h-28",
      )}
      style={{
        gridTemplateRows: `1.25rem ${rows ? `repeat(${rows}, 1.75rem) ` : ""}${over ? "1.5rem " : ""}minmax(0.25rem, 1fr)`,
      }}
    >
      {days.map((day, column) => (
        <Day
          key={toDay(day)}
          day={day}
          column={column}
          today={toDay(day) === today}
          outside={month !== undefined && day.getMonth() !== month}
          preview={preview !== null && toDay(day) >= preview[0] && toDay(day) <= preview[1]}
        />
      ))}
      {shown.map((bar) => (
        <IssueBar key={bar.issue.id} bar={bar} first={first} {...shared} />
      ))}
      {over &&
        days.map((day, column) => {
          const hidden = bars.filter(
            (bar) => bar.lane >= limit && bar.from <= column && bar.to >= column,
          ).length;
          if (!hidden) return null;
          return (
            <Button
              key={toDay(day)}
              variant="ghost"
              size="xs"
              // Its text stands below the number of the day.
              className="z-10 mx-0.5 min-w-0 justify-start px-1.25"
              style={{ gridColumn: column + 1, gridRow: rows + 2 }}
              aria-expanded={open}
              aria-label={`${formatDay(toDay(day))}: ${t(
                open ? "planning.calendar.less" : "planning.calendar.more",
                { count: hidden },
              )}`}
              onClick={onToggle}
            >
              {t(open ? "planning.calendar.less" : "planning.calendar.more", { count: hidden })}
            </Button>
          );
        })}
    </div>
  );
}

function Day({
  day,
  column,
  today,
  outside,
  preview,
}: {
  day: Date;
  column: number;
  today: boolean;
  outside: boolean;
  /** The dragged issue would cover this day. */
  preview: boolean;
}) {
  const key = toDay(day);
  const { setNodeRef } = useDroppable({ id: key });
  return (
    <div
      ref={setNodeRef}
      data-day={key}
      className={cn(
        "border-b px-2 pt-0.5",
        column < 6 && "border-r",
        outside && "bg-muted/40",
        preview && "bg-accent",
      )}
      style={{ gridColumn: column + 1, gridRow: "1 / -1" }}
    >
      <p
        className={cn(
          "text-xs tabular-nums",
          today ? "font-semibold text-foreground underline" : "text-muted-foreground",
        )}
      >
        <span aria-hidden="true">{day.getDate()}</span>
        <span className="sr-only">{formatDay(key)}</span>
        {today && <span className="ml-1">{t("planning.today")}</span>}
      </p>
    </div>
  );
}

const barClass =
  "flex h-7 w-full min-w-0 items-center gap-1.5 rounded-md border bg-card px-1.5 text-left text-xs outline-none hover:bg-muted focus-visible:ring-2 focus-visible:ring-ring";

function BarText({ issue, statuses }: { issue: Issue; statuses: Status[] }) {
  const status = statuses.find((item) => item.id === issue.status_id);
  return (
    <>
      {status && <StatusIcon status={status} className="size-3.5" />}
      <span className="truncate text-muted-foreground tabular-nums">{issue.key}</span>
      <span className={cn("min-w-0 flex-1 truncate", issue.resolved_at && "line-through")}>
        {issue.title}
      </span>
    </>
  );
}

function IssueBar({
  bar: { issue, lane, from, to, before, after },
  first,
  writable,
  keysId,
  statuses,
  onKeyDown,
  focus,
}: Shared & { bar: Bar; first: boolean }) {
  const span = daySpan(issue) as [string, string];
  const move = useDraggable({
    id: `${issue.id}:move:${span[0]}:${from}:${lane}:${first}`,
    data: { issueId: issue.id, mode: "move" },
    disabled: !writable,
  });
  const label = t("planning.calendar.bar", {
    key: issue.key,
    title: issue.title,
    start: formatDay(span[0]),
    end: formatDay(span[1]),
  });
  return (
    <div
      className="group relative z-10 min-w-0 px-1"
      style={{ gridColumn: `${from + 1} / ${to + 2}`, gridRow: lane + 2 }}
    >
      <button
        type="button"
        ref={(element) => {
          move.setNodeRef(element);
          if (element && focus.current === `${issue.id}:${span[0]}:${span[1]}`) {
            element.focus();
            focus.current = null;
          }
        }}
        {...move.listeners}
        onKeyDown={(event) => onKeyDown(event, issue)}
        onClick={() => openIssue(issue.key)}
        // A bar that goes on from the week above is one stop for the keyboard, not two.
        tabIndex={before && !first ? -1 : 0}
        aria-label={label}
        aria-describedby={writable ? keysId : undefined}
        title={label}
        className={cn(
          barClass,
          before && "rounded-l-none border-l-0",
          after && "rounded-r-none border-r-0",
          writable && "cursor-grab touch-manipulation",
          move.isDragging && "opacity-50",
        )}
      >
        <BarText issue={issue} statuses={statuses} />
      </button>
      {writable && !before && <Handle issueId={issue.id} mode="start" day={span[0]} />}
      {writable && !after && <Handle issueId={issue.id} mode="end" day={span[1]} />}
    </div>
  );
}

/** An end of a bar, dragged with the pointer. The keyboard does the same on the bar itself. */
function Handle({ issueId, mode, day }: { issueId: string; mode: Mode; day: string }) {
  const { setNodeRef, listeners } = useDraggable({
    id: `${issueId}:${mode}:${day}`,
    data: { issueId, mode },
  });
  return (
    <span
      ref={setNodeRef}
      {...listeners}
      aria-hidden="true"
      className={cn(
        "absolute inset-y-1 w-1.5 cursor-ew-resize touch-none rounded-sm group-hover:bg-foreground/30",
        mode === "start" ? "left-1" : "right-1",
      )}
    />
  );
}

function Undated({ issue, writable, statuses }: Shared & { issue: Issue }) {
  const { setNodeRef, listeners, transform, isDragging } = useDraggable({
    id: `${issue.id}:undated`,
    data: { issueId: issue.id, mode: "move" },
    disabled: !writable,
  });
  return (
    <button
      type="button"
      ref={setNodeRef}
      {...listeners}
      onClick={() => openIssue(issue.key)}
      title={issue.title}
      style={transform ? { transform: `translate(${transform.x}px, ${transform.y}px)` } : undefined}
      className={cn(
        barClass,
        writable && "cursor-grab touch-manipulation",
        isDragging && "relative z-20 shadow-md",
      )}
    >
      <BarText issue={issue} statuses={statuses} />
    </button>
  );
}
