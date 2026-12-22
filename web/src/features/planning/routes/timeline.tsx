import { useVirtualizer } from "@tanstack/react-virtual";
import {
  addDays,
  differenceInCalendarDays,
  eachMonthOfInterval,
  eachWeekOfInterval,
  getDaysInMonth,
  max,
  min,
  startOfWeek,
} from "date-fns";
import { CalendarCog, ChartNoAxesGantt } from "lucide-react";
import {
  type CSSProperties,
  type KeyboardEvent,
  type PointerEvent,
  useEffect,
  useId,
  useRef,
  useState,
} from "react";
import { useIssues, useUpdateIssue } from "@/api/issues";
import { canWriteProject } from "@/api/projects";
import type { Issue } from "@/api/types";
import { EmptyState } from "@/components/empty-state";
import { ErrorState } from "@/components/error-state";
import { IconButton } from "@/components/icon-button";
import { IssueTypeIcon } from "@/components/issue-icons";
import { ViewLine } from "@/components/layout";
import { ListSkeleton } from "@/components/skeletons";
import { Button } from "@/components/ui/button";
import { ToggleGroup, ToggleGroupItem } from "@/components/ui/toggle-group";
import {
  CutOffNotice,
  DisplayMenu,
  DisplaySwitch,
  hasFilters,
  IssueToolbar,
  openIssue,
  useIssueFilters,
} from "@/features/issues";
import { TopBar, useProject, useWorkspace } from "@/features/shell";
import { useWeekStart } from "@/hooks/use-week-start";
import { getLocale, t } from "@/i18n";
import { formatDay, parseDay, toDay } from "@/lib/format";
import { persisted } from "@/lib/persisted";
import { cn } from "@/lib/utils";
import { type DateChange, DatesDialog } from "../dates-dialog";
import { isDated, type Mode, type Row, shifted, timelineRows } from "../timeline-model";

/** Pixels per day. */
const zooms = { week: 32, month: 12, quarter: 4 };
type Zoom = keyof typeof zooms;

const storedZoom = persisted<string>("timeline-zoom", "month");
/** Finished issues lie in the past, so they would fill the first screen with empty rows. */
const showDone = persisted("timeline-done", false);
const rowHeight = 36;

export default function TimelineRoute() {
  const workspace = useWorkspace();
  const project = useProject();
  const stored = storedZoom.use();
  const zoom: Zoom = stored in zooms ? (stored as Zoom) : "month";
  const dayWidth = zooms[zoom];
  const { filters, setFilters } = useIssueFilters();
  const done = showDone.use();
  const issues = useIssues(workspace.id, {
    ...filters,
    project_id: project.id,
    ...(!done && !filters.category && !filters.status_id && { category: ["!done"] }),
  });
  const reschedule = useUpdateIssue();
  const [undated, setUndated] = useState(false);
  const [editing, setEditing] = useState<Issue | null>(null);
  const [announcement, setAnnouncement] = useState("");
  const scroller = useRef<HTMLDivElement>(null);
  const writable = canWriteProject(project);
  const weekStartsOn = useWeekStart();
  const keysId = useId();

  const items = issues.data?.items ?? [];
  const rows = timelineRows(items, undated);
  const today = parseDay(toDay(new Date()));
  const dates = items.flatMap((item) =>
    [item.start_date, item.due_date].filter((day) => day !== null).map(parseDay),
  );
  const from = addDays(min([today, ...dates]), -14);
  // Far enough that the rows reach the end of the frame at every zoom.
  const reach = Math.max(90, Math.ceil(window.screen.width / dayWidth));
  const to = addDays(max([today, ...dates]), reach);
  const offset = (day: Date) => differenceInCalendarDays(day, from) * dayWidth;
  const width = offset(to) + dayWidth;
  const todayLeft = offset(today) + dayWidth / 2;
  /** The view opens at the start of last week, so that its first date is not cut off. */
  const home = offset(startOfWeek(addDays(today, -7), { weekStartsOn }));

  const virtual = useVirtualizer({
    count: rows.length,
    getScrollElement: () => scroller.current,
    estimateSize: () => rowHeight,
    overscan: 10,
  });

  // Opens at today, and returns there when the zoom changes.
  const loaded = issues.data !== undefined;
  // biome-ignore lint/correctness/useExhaustiveDependencies: later edits must not move the view
  useEffect(() => {
    if (loaded) scroller.current?.scrollTo({ left: home });
  }, [loaded, dayWidth]);

  const save = (change: DateChange) => {
    reschedule.mutate(change);
    const issue = items.find((item) => item.id === change.id);
    if (!issue) return;
    const next = { ...issue, ...change };
    const day = next.due_date || next.start_date;
    if (day) {
      setAnnouncement(t("planning.calendar.moved", { key: issue.key, date: formatDay(day) }));
    }
  };

  const months = eachMonthOfInterval({ start: from, end: to });
  const weeks =
    zoom === "quarter" ? [] : eachWeekOfInterval({ start: from, end: to }, { weekStartsOn });

  return (
    <div className="flex h-full min-h-0 flex-col">
      <TopBar title={t("common.nav.timeline")} />
      <IssueToolbar
        workspaceId={workspace.id}
        projectId={project.id}
        filters={filters}
        onChange={setFilters}
        display={
          <DisplayMenu>
            <DisplaySwitch
              label={t("issues.display.done")}
              checked={done}
              onChange={showDone.set}
            />
            <DisplaySwitch
              label={t("planning.timeline.undated")}
              checked={undated}
              onChange={setUndated}
            />
          </DisplayMenu>
        }
      />
      <ViewLine
        end={
          <ToggleGroup
            type="single"
            variant="outline"
            size="sm"
            spacing={0}
            value={zoom}
            onValueChange={(next) => next && storedZoom.set(next)}
            aria-label={t("planning.timeline.zoom")}
          >
            <ToggleGroupItem value="week">{t("planning.timeline.week")}</ToggleGroupItem>
            <ToggleGroupItem value="month">{t("planning.timeline.month")}</ToggleGroupItem>
            <ToggleGroupItem value="quarter">{t("planning.timeline.quarter")}</ToggleGroupItem>
          </ToggleGroup>
        }
      >
        <Button
          variant="ghost"
          size="sm"
          edge="start"
          onClick={() => scroller.current?.scrollTo({ left: home })}
        >
          {t("planning.today")}
        </Button>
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
      {issues.isPending && <ListSkeleton />}
      {issues.isError && <ErrorState error={issues.error} onRetry={() => void issues.refetch()} />}
      {issues.data && rows.length === 0 && (
        <EmptyState
          icon={ChartNoAxesGantt}
          title={t("planning.timeline.emptyTitle")}
          description={t("planning.timeline.emptyDescription")}
          action={
            <>
              {items.some((item) => !isDated(item)) && (
                <Button variant="outline" onClick={() => setUndated(true)}>
                  {t("planning.timeline.undated")}
                </Button>
              )}
              {hasFilters(filters) ? (
                <Button variant="outline" onClick={() => setFilters({})}>
                  {t("planning.clearFilters")}
                </Button>
              ) : (
                !done && (
                  <Button variant="outline" onClick={() => showDone.set(true)}>
                    {t("issues.display.done")}
                  </Button>
                )
              )}
            </>
          }
        />
      )}
      {rows.length > 0 && (
        <div
          ref={scroller}
          className="m-(--gutter) min-h-64 flex-1 overflow-auto rounded-lg border"
        >
          {/* The names take at most two fifths of the box, which ends a gutter before the area. */}
          <div className="relative w-max [--names:min(20rem,40cqw-1rem)]">
            <div className="sticky top-0 z-20 flex h-10 border-b bg-background">
              <div className="sticky left-0 z-10 w-(--names) shrink-0 border-r bg-background" />
              <div className="relative shrink-0 overflow-clip" style={{ width }}>
                {months.map((month) => (
                  <span
                    key={month.getTime()}
                    className={cn(
                      "absolute border-l text-xs whitespace-nowrap",
                      weeks.length > 0 ? "top-0.5" : "inset-y-0 content-center",
                    )}
                    style={{ left: offset(month), width: getDaysInMonth(month) * dayWidth }}
                  >
                    {/* Stays in view until the next month pushes it out. */}
                    <span className="sticky left-(--names) inline-block px-1">
                      {month.toLocaleDateString(getLocale(), { month: "short", year: "numeric" })}
                    </span>
                  </span>
                ))}
                {weeks.map((day) => (
                  <span
                    key={day.getTime()}
                    className="absolute bottom-0.5 border-l pl-1 text-muted-foreground text-xs tabular-nums"
                    style={{ left: offset(day) }}
                  >
                    {day.getDate()}
                  </span>
                ))}
              </div>
            </div>
            <div className="relative" style={{ height: virtual.getTotalSize() }}>
              <div
                className="pointer-events-none absolute inset-y-0 border-primary border-l"
                style={{ left: `calc(var(--names) + ${todayLeft}px)` }}
              >
                <span className="sr-only">{t("planning.today")}</span>
              </div>
              {virtual.getVirtualItems().map((item) => {
                const row = rows[item.index] as Row;
                return (
                  <TimelineRow
                    key={row.issue.id}
                    row={row}
                    top={item.start}
                    width={width}
                    dayWidth={dayWidth}
                    offset={offset}
                    type={project.types.find((type) => type.id === row.issue.type_id)}
                    writable={writable}
                    keysId={keysId}
                    onSave={save}
                    onEdit={() => setEditing(row.issue)}
                  />
                );
              })}
            </div>
          </div>
        </div>
      )}
      <DatesDialog issue={editing} onClose={() => setEditing(null)} onSave={save} />
    </div>
  );
}

interface TimelineRowProps {
  row: Row;
  top: number;
  width: number;
  dayWidth: number;
  offset: (day: Date) => number;
  type: Parameters<typeof IssueTypeIcon>[0]["type"] | undefined;
  writable: boolean;
  /** The text that explains the keys of a bar. */
  keysId: string;
  onSave: (change: DateChange) => void;
  onEdit: () => void;
}

function TimelineRow({
  row: { issue, depth },
  top,
  width,
  dayWidth,
  offset,
  type,
  writable,
  keysId,
  onSave,
  onEdit,
}: TimelineRowProps) {
  const [drag, setDrag] = useState<{ mode: Mode; x: number; days: number } | null>(null);
  const moved = useRef(false);
  const shown = drag?.days ? { ...issue, ...shifted(issue, drag.mode, drag.days) } : issue;
  const start = shown.start_date ?? shown.due_date;
  const end = shown.due_date ?? shown.start_date;

  const onPointerDown = (mode: Mode) => (event: PointerEvent) => {
    moved.current = false;
    if (!writable || event.button !== 0) return;
    event.stopPropagation();
    event.currentTarget.setPointerCapture(event.pointerId);
    setDrag({ mode, x: event.clientX, days: 0 });
  };
  const onPointerMove = (event: PointerEvent) => {
    // The end handles are inside the bar, which must not handle their events again.
    event.stopPropagation();
    if (!drag) return;
    const days = Math.round((event.clientX - drag.x) / dayWidth);
    if (days !== drag.days) {
      moved.current = true;
      setDrag({ ...drag, days });
    }
  };
  const onPointerUp = (event: PointerEvent) => {
    event.stopPropagation();
    if (drag?.days) onSave(shifted(issue, drag.mode, drag.days));
    setDrag(null);
  };
  const onKeyDown = (event: KeyboardEvent) => {
    // Enter also arrives as a click, and only the click that ends a drag must not open the issue.
    moved.current = false;
    const by = event.key === "ArrowLeft" ? -1 : event.key === "ArrowRight" ? 1 : 0;
    if (!by || !event.shiftKey || !writable) return;
    event.preventDefault();
    onSave(shifted(issue, event.altKey ? "end" : event.ctrlKey ? "start" : "move", by));
  };
  const handlers = (mode: Mode) => ({
    onPointerDown: onPointerDown(mode),
    onPointerMove,
    onPointerUp,
    onPointerCancel: () => setDrag(null),
  });

  return (
    <div className="group absolute left-0 flex h-9 border-b" style={{ top }}>
      <div className="sticky left-0 z-10 flex w-(--names) shrink-0 items-center gap-2 border-r bg-background px-3">
        <button
          type="button"
          onClick={() => openIssue(issue.key)}
          title={`${issue.key} ${issue.title}`}
          className="flex min-w-0 flex-1 items-center gap-2 rounded-sm text-left outline-none hover:underline focus-visible:ring-2 focus-visible:ring-ring"
        >
          <span className="w-16 shrink-0 truncate text-muted-foreground text-xs tabular-nums @max-2xl:hidden">
            {issue.key}
          </span>
          {/* Only the title is indented, so that the keys stay in one column. */}
          <span
            className="flex min-w-0 flex-1 items-center gap-2 pl-[calc(var(--depth)*1.5rem)] @max-xl:pl-[calc(var(--depth)*0.75rem)]"
            style={{ "--depth": Math.min(depth, 4) } as CSSProperties}
          >
            {type && <IssueTypeIcon type={type} className="@max-xl:hidden" />}
            <span className={cn("truncate", issue.resolved_at && "line-through")}>
              {issue.title}
            </span>
          </span>
        </button>
        {writable && (
          <IconButton
            label={t("planning.dates.title", { key: issue.key })}
            size="icon-xs"
            edge="end"
            // Lies over the end of the title. Fingers have no hover, so there it takes its place.
            className="bg-background not-pointer-coarse:absolute not-pointer-coarse:right-3 not-pointer-coarse:opacity-0 group-focus-within:opacity-100 group-hover:opacity-100"
            onClick={onEdit}
          >
            <CalendarCog aria-hidden="true" />
          </IconButton>
        )}
      </div>
      <div className="relative shrink-0" style={{ width }}>
        {start && end && (
          <button
            type="button"
            {...handlers("move")}
            onKeyDown={onKeyDown}
            onClick={() => !moved.current && openIssue(issue.key)}
            aria-label={t("planning.timeline.bar", {
              key: issue.key,
              title: issue.title,
              start: formatDay(start),
              end: formatDay(end),
            })}
            aria-describedby={writable ? keysId : undefined}
            title={`${formatDay(start)} – ${formatDay(end)}`}
            className={cn(
              "absolute top-2 flex h-5 rounded-sm border border-foreground/30 bg-muted outline-none hover:bg-accent focus-visible:ring-2 focus-visible:ring-ring",
              issue.resolved_at && "border-dashed",
              writable && "cursor-grab touch-none",
              drag && "cursor-grabbing shadow-md",
            )}
            style={{
              left: offset(parseDay(start)),
              width: Math.max(
                offset(parseDay(end)) - offset(parseDay(start)) + dayWidth,
                dayWidth,
                8,
              ),
            }}
          >
            {writable && (
              <>
                <span
                  {...handlers("start")}
                  className="absolute inset-y-0 -left-1 w-2 cursor-ew-resize"
                />
                <span
                  {...handlers("end")}
                  className="absolute inset-y-0 -right-1 w-2 cursor-ew-resize"
                />
              </>
            )}
          </button>
        )}
      </div>
    </div>
  );
}
