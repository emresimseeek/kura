import { useVirtualizer } from "@tanstack/react-virtual";
import {
  addDays,
  differenceInCalendarDays,
  eachMonthOfInterval,
  eachWeekOfInterval,
  max,
  min,
} from "date-fns";
import { CalendarCog, ChartNoAxesGantt } from "lucide-react";
import { type KeyboardEvent, type PointerEvent, useEffect, useRef, useState } from "react";
import { useIssues, useUpdateIssue } from "@/api/issues";
import { canWriteProject } from "@/api/projects";
import type { Issue } from "@/api/types";
import { EmptyState } from "@/components/empty-state";
import { ErrorState } from "@/components/error-state";
import { IconButton } from "@/components/icon-button";
import { IssueTypeIcon } from "@/components/issue-icons";
import { ListSkeleton } from "@/components/skeletons";
import { Button } from "@/components/ui/button";
import { Label } from "@/components/ui/label";
import { Switch } from "@/components/ui/switch";
import { ToggleGroup, ToggleGroupItem } from "@/components/ui/toggle-group";
import { CutOffNotice, IssueFilterBar, openIssue, useIssueFilters } from "@/features/issues";
import { TopBar, useProject, useWorkspace } from "@/features/shell";
import { useWeekStart } from "@/hooks/use-week-start";
import { getLocale, t } from "@/i18n";
import { formatDay, parseDay, toDay } from "@/lib/format";
import { persisted } from "@/lib/persisted";
import { cn } from "@/lib/utils";
import { type DateChange, DatesDialog } from "../dates-dialog";
import { isDated, type Row, timelineRows } from "../timeline-model";

/** Pixels per day. */
const zooms = { week: 32, month: 12, quarter: 4 };
type Zoom = keyof typeof zooms;
type Mode = "move" | "start" | "end";

const storedZoom = persisted<string>("timeline-zoom", "month");
const rowHeight = 36;

const shiftDay = (day: string, by: number) => toDay(addDays(parseDay(day), by));

/** New dates after moving the whole bar or one of its ends. Ends never cross. */
function shifted(issue: Issue, mode: Mode, by: number): DateChange {
  const start = issue.start_date ?? (issue.due_date as string);
  const end = issue.due_date ?? (issue.start_date as string);
  if (mode === "move") {
    return {
      id: issue.id,
      ...(issue.start_date && { start_date: shiftDay(issue.start_date, by) }),
      ...(issue.due_date && { due_date: shiftDay(issue.due_date, by) }),
    };
  }
  const moved = shiftDay(mode === "start" ? start : end, by);
  // YYYY-MM-DD sorts like the days it names.
  return mode === "start"
    ? { id: issue.id, start_date: [moved, end].sort()[0], due_date: end }
    : { id: issue.id, start_date: start, due_date: [moved, start].sort()[1] };
}

export default function TimelineRoute() {
  const workspace = useWorkspace();
  const project = useProject();
  const stored = storedZoom.use();
  const zoom: Zoom = stored in zooms ? (stored as Zoom) : "month";
  const dayWidth = zooms[zoom];
  const { filters, setFilters } = useIssueFilters();
  const issues = useIssues(workspace.id, { ...filters, project_id: project.id });
  const reschedule = useUpdateIssue();
  const [undated, setUndated] = useState(false);
  const [editing, setEditing] = useState<Issue | null>(null);
  const [announcement, setAnnouncement] = useState("");
  const scroller = useRef<HTMLDivElement>(null);
  const writable = canWriteProject(project);
  const weekStartsOn = useWeekStart();

  const items = issues.data?.items ?? [];
  const rows = timelineRows(items, undated);
  const today = parseDay(toDay(new Date()));
  const dates = items.flatMap((item) =>
    [item.start_date, item.due_date].filter((day) => day !== null).map(parseDay),
  );
  const from = addDays(min([today, ...dates]), -14);
  const to = addDays(max([today, ...dates]), 90);
  const offset = (day: Date) => differenceInCalendarDays(day, from) * dayWidth;
  const width = offset(to) + dayWidth;
  const todayLeft = offset(today) + dayWidth / 2;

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
    if (loaded) scroller.current?.scrollTo({ left: Math.max(0, todayLeft - 7 * dayWidth) });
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
      <div className="flex flex-wrap items-center gap-2 border-b px-4 py-2">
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
        <Button
          variant="outline"
          size="sm"
          onClick={() =>
            scroller.current?.scrollTo({ left: Math.max(0, todayLeft - 7 * dayWidth) })
          }
        >
          {t("planning.today")}
        </Button>
        <Label className="gap-2">
          <Switch checked={undated} onCheckedChange={setUndated} />
          {t("planning.timeline.undated")}
        </Label>
        <IssueFilterBar
          workspaceId={workspace.id}
          projectId={project.id}
          filters={filters}
          onChange={setFilters}
        />
      </div>
      <p className="sr-only" aria-live="polite">
        {announcement}
      </p>
      {writable && (
        <p className="px-4 py-1 text-muted-foreground text-xs">{t("planning.timeline.hint")}</p>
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
              {Object.values(filters).some(Boolean) && (
                <Button variant="outline" onClick={() => setFilters({})}>
                  {t("planning.clearFilters")}
                </Button>
              )}
            </>
          }
        />
      )}
      {rows.length > 0 && (
        <div ref={scroller} className="min-h-64 flex-1 overflow-auto border-t">
          <div className="relative w-max [--names:9rem] sm:[--names:20rem]">
            <div className="sticky top-0 z-20 flex h-10 border-b bg-background">
              <div className="sticky left-0 z-10 w-(--names) shrink-0 border-r bg-background" />
              <div className="relative shrink-0 overflow-hidden" style={{ width }}>
                {months.map((month) => (
                  <span
                    key={month.getTime()}
                    className="absolute top-0.5 border-l pl-1 text-xs whitespace-nowrap"
                    style={{ left: offset(month) }}
                  >
                    {month.toLocaleDateString(getLocale(), { month: "short", year: "2-digit" })}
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
    const by = event.key === "ArrowLeft" ? -1 : event.key === "ArrowRight" ? 1 : 0;
    if (!by || !event.shiftKey || !writable) return;
    event.preventDefault();
    onSave(shifted(issue, event.altKey ? "end" : "move", by));
  };
  const handlers = (mode: Mode) => ({
    onPointerDown: onPointerDown(mode),
    onPointerMove,
    onPointerUp,
    onPointerCancel: () => setDrag(null),
  });

  return (
    <div className="group absolute left-0 flex h-9 border-b" style={{ top }}>
      <div
        className="sticky left-0 z-10 flex w-(--names) shrink-0 items-center gap-1.5 border-r bg-background pr-1"
        style={{ paddingLeft: 12 + Math.min(depth, 4) * 14 }}
      >
        {type && <IssueTypeIcon type={type} className="max-sm:hidden" />}
        <button
          type="button"
          onClick={() => openIssue(issue.key)}
          title={issue.title}
          className="flex min-w-0 flex-1 gap-1.5 rounded-sm text-left outline-none hover:underline focus-visible:ring-2 focus-visible:ring-ring"
        >
          <span className="shrink-0 text-muted-foreground tabular-nums max-sm:hidden">
            {issue.key}
          </span>
          <span className={cn("truncate", issue.resolved_at && "line-through")}>{issue.title}</span>
        </button>
        {writable && (
          <IconButton
            label={t("planning.dates.title", { key: issue.key })}
            size="icon-xs"
            className="opacity-0 group-focus-within:opacity-100 group-hover:opacity-100 max-sm:opacity-100"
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
