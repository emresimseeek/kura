import {
  DndContext,
  MouseSensor,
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
import { type KeyboardEvent, useRef, useState } from "react";
import { useIssues, useUpdateIssue } from "@/api/issues";
import { canWriteProject } from "@/api/projects";
import type { Issue } from "@/api/types";
import { EmptyState } from "@/components/empty-state";
import { ErrorState } from "@/components/error-state";
import { IconButton } from "@/components/icon-button";
import { StatusIcon } from "@/components/issue-icons";
import { ListSkeleton } from "@/components/skeletons";
import { Button } from "@/components/ui/button";
import { ToggleGroup, ToggleGroupItem } from "@/components/ui/toggle-group";
import { CutOffNotice, IssueFilterBar, openIssue, useIssueFilters } from "@/features/issues";
import { TopBar, useProject, useWorkspace } from "@/features/shell";
import { getLocale, t } from "@/i18n";
import { formatDay, parseDay, toDay } from "@/lib/format";
import { persisted } from "@/lib/persisted";
import { cn } from "@/lib/utils";
import { groupBy } from "../group";

type View = "month" | "week";
const storedView = persisted<string>("calendar-view", "month");
const monthLimit = 4;
const week = { weekStartsOn: 1 } as const;
const steps: Record<string, number> = { ArrowLeft: -1, ArrowRight: 1, ArrowUp: -7, ArrowDown: 7 };

export default function CalendarRoute() {
  const workspace = useWorkspace();
  const project = useProject();
  const view: View = storedView.use() === "week" ? "week" : "month";
  const [cursor, setCursor] = useState(() => new Date());
  const [announcement, setAnnouncement] = useState("");
  const focusNext = useRef<string | null>(null);
  const { filters, setFilters } = useIssueFilters();
  const issues = useIssues(workspace.id, { ...filters, project_id: project.id });
  const reschedule = useUpdateIssue();
  // A finger scrolls the page, and drags only after it rests on a card.
  const sensors = useSensors(
    useSensor(MouseSensor, { activationConstraint: { distance: 4 } }),
    useSensor(TouchSensor, { activationConstraint: { delay: 250, tolerance: 8 } }),
  );
  const writable = canWriteProject(project);

  const first = startOfWeek(view === "month" ? startOfMonth(cursor) : cursor, week);
  const last = endOfWeek(view === "month" ? endOfMonth(cursor) : cursor, week);
  const days = Array.from({ length: differenceInCalendarDays(last, first) + 1 }, (_, index) =>
    addDays(first, index),
  );
  const items = issues.data?.items ?? [];
  const byDay = groupBy(
    items.filter((item) => item.due_date !== null),
    (item) => item.due_date as string,
  );
  const undated = items.filter((item) => item.due_date === null && item.resolved_at === null);

  const move = (issue: Issue, due: string) => {
    if (!writable || due === issue.due_date) return;
    // A start after the new due date would be wrong, so it follows.
    const start = issue.start_date && issue.start_date > due ? due : undefined;
    reschedule.mutate({ id: issue.id, due_date: due, ...(start && { start_date: start }) });
    setAnnouncement(t("planning.calendar.moved", { key: issue.key, date: formatDay(due) }));
  };

  const onKeyDown = (event: KeyboardEvent, issue: Issue) => {
    const step = steps[event.key];
    if (!event.shiftKey || step === undefined || !issue.due_date || !writable) return;
    event.preventDefault();
    const next = addDays(parseDay(issue.due_date), step);
    focusNext.current = issue.id;
    // The view follows an issue that leaves it, so the focus is not lost.
    const gone =
      view === "month" ? next.getMonth() !== cursor.getMonth() : next < first || next > last;
    if (gone) setCursor(next);
    move(issue, toDay(next));
  };

  const card = (issue: Issue) => (
    <Card
      key={issue.id}
      issue={issue}
      draggable={writable}
      status={project.statuses.find((status) => status.id === issue.status_id)}
      onKeyDown={onKeyDown}
      focus={focusNext}
    />
  );

  const shift = (amount: number) =>
    setCursor(view === "month" ? addMonths(cursor, amount) : addDays(cursor, amount * 7));
  const heading =
    view === "month"
      ? cursor.toLocaleDateString(getLocale(), { month: "long", year: "numeric" })
      : `${formatDay(toDay(first))} – ${formatDay(toDay(last))}`;

  return (
    <div className="flex min-h-full flex-col">
      <TopBar title={t("common.nav.calendar")} />
      <div className="flex flex-wrap items-center gap-2 border-b px-4 py-2">
        <IconButton label={t("planning.calendar.previous")} onClick={() => shift(-1)}>
          <ChevronLeft aria-hidden="true" />
        </IconButton>
        <IconButton label={t("planning.calendar.next")} onClick={() => shift(1)}>
          <ChevronRight aria-hidden="true" />
        </IconButton>
        <Button variant="outline" size="sm" onClick={() => setCursor(new Date())}>
          {t("planning.today")}
        </Button>
        <h2 className="font-medium tabular-nums" aria-live="polite">
          {heading}
        </h2>
        <ToggleGroup
          type="single"
          variant="outline"
          size="sm"
          spacing={0}
          value={view}
          onValueChange={(next) => next && storedView.set(next)}
          aria-label={t("planning.calendar.view")}
          className="ml-auto"
        >
          <ToggleGroupItem value="month">{t("planning.calendar.month")}</ToggleGroupItem>
          <ToggleGroupItem value="week">{t("planning.calendar.week")}</ToggleGroupItem>
        </ToggleGroup>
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
        <p className="px-4 pt-2 text-muted-foreground text-xs">{t("planning.calendar.hint")}</p>
      )}
      <CutOffNotice list={issues.data} />
      {issues.isPending && <ListSkeleton />}
      {issues.isError && <ErrorState error={issues.error} onRetry={() => void issues.refetch()} />}
      {issues.data && (
        <DndContext
          sensors={sensors}
          onDragEnd={({ active, over }) => {
            const issue = items.find((item) => item.id === active.id);
            if (issue && over) move(issue, String(over.id));
          }}
        >
          {items.length === 0 && (
            <EmptyState
              icon={CalendarDays}
              title={t("planning.calendar.emptyTitle")}
              description={t("planning.calendar.emptyDescription")}
              action={
                Object.values(filters).some(Boolean) && (
                  <Button variant="outline" onClick={() => setFilters({})}>
                    {t("planning.clearFilters")}
                  </Button>
                )
              }
            />
          )}
          <div className="grid grid-cols-1 sm:grid-cols-7">
            {days.slice(0, 7).map((day) => (
              <div
                key={day.getDay()}
                className="border-b px-2 py-1 text-muted-foreground text-xs max-sm:hidden"
              >
                {day.toLocaleDateString(getLocale(), { weekday: "short" })}
              </div>
            ))}
            {days.map((day) => {
              const key = toDay(day);
              const list = byDay.get(key) ?? [];
              const outside = view === "month" && day.getMonth() !== cursor.getMonth();
              const shown = view === "month" ? list.slice(0, monthLimit) : list;
              return (
                <Day
                  key={key}
                  day={day}
                  outside={outside}
                  tall={view === "week"}
                  // On a narrow screen the month is an agenda of the days that have something.
                  hideNarrow={view === "month" && (outside || list.length === 0)}
                >
                  {shown.map(card)}
                  {list.length > shown.length && (
                    <Button
                      variant="ghost"
                      size="xs"
                      className="justify-start"
                      onClick={() => {
                        setCursor(day);
                        storedView.set("week");
                      }}
                    >
                      {t("planning.calendar.more", { count: list.length - shown.length })}
                    </Button>
                  )}
                </Day>
              );
            })}
          </div>
          {undated.length > 0 && (
            <section className="border-t px-4 py-3">
              <h2 className="mb-2 font-medium">
                {t("planning.calendar.noDue", { count: undated.length })}
              </h2>
              <div className="grid max-h-60 gap-1 overflow-auto sm:grid-cols-3 lg:grid-cols-4">
                {undated.map(card)}
              </div>
            </section>
          )}
        </DndContext>
      )}
    </div>
  );
}

function Day({
  day,
  outside,
  tall,
  hideNarrow,
  children,
}: {
  day: Date;
  outside: boolean;
  tall: boolean;
  hideNarrow: boolean;
  children: React.ReactNode;
}) {
  const key = toDay(day);
  const { setNodeRef, isOver } = useDroppable({ id: key });
  const today = key === toDay(new Date());
  return (
    <section
      ref={setNodeRef}
      aria-label={formatDay(key)}
      className={cn(
        "flex min-w-0 flex-col gap-1 border-b p-1 sm:border-r",
        tall ? "sm:min-h-96" : "sm:min-h-28",
        outside && "bg-muted/40",
        isOver && "bg-accent",
        hideNarrow && "max-sm:hidden",
      )}
    >
      <p
        className={cn(
          "px-1 text-xs tabular-nums",
          today ? "font-semibold text-foreground underline" : "text-muted-foreground",
        )}
      >
        <span className="sm:hidden">{formatDay(key)}</span>
        <span className="max-sm:hidden">{day.getDate()}</span>
        {today && <span className="ml-1">{t("planning.today")}</span>}
      </p>
      {children}
    </section>
  );
}

function Card({
  issue,
  status,
  draggable,
  onKeyDown,
  focus,
}: {
  issue: Issue;
  status: Parameters<typeof StatusIcon>[0]["status"] | undefined;
  draggable: boolean;
  onKeyDown: (event: KeyboardEvent, issue: Issue) => void;
  focus: React.RefObject<string | null>;
}) {
  const { setNodeRef, listeners, transform, isDragging } = useDraggable({
    id: issue.id,
    disabled: !draggable,
  });
  return (
    <button
      type="button"
      ref={(element) => {
        setNodeRef(element);
        if (element && focus.current === issue.id) {
          element.focus();
          focus.current = null;
        }
      }}
      {...listeners}
      onKeyDown={(event) => onKeyDown(event, issue)}
      onClick={() => openIssue(issue.key)}
      title={issue.title}
      style={transform ? { transform: `translate(${transform.x}px, ${transform.y}px)` } : undefined}
      className={cn(
        "flex h-7 min-w-0 shrink-0 items-center gap-1.5 rounded-md border bg-card px-1.5 text-left text-xs outline-none hover:bg-muted focus-visible:ring-2 focus-visible:ring-ring",
        draggable && "cursor-grab touch-manipulation",
        isDragging && "relative z-10 shadow-md",
      )}
    >
      {status && <StatusIcon status={status} className="size-3.5" />}
      <span className="shrink-0 text-muted-foreground tabular-nums">{issue.key}</span>
      <span className={cn("truncate", issue.resolved_at && "line-through")}>{issue.title}</span>
    </button>
  );
}
