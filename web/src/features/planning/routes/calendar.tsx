import {
  DndContext,
  type DragEndEvent,
  DragOverlay,
  type DragStartEvent,
  MouseSensor,
  pointerWithin,
  TouchSensor,
  useSensor,
  useSensors,
} from "@dnd-kit/core";
import { differenceInCalendarDays } from "date-fns";
import { CalendarOff, Plus } from "lucide-react";
import {
  type KeyboardEvent,
  useEffect,
  useEffectEvent,
  useId,
  useMemo,
  useRef,
  useState,
} from "react";
import { createPortal } from "react-dom";
import { useIssues, useUpdateIssue } from "@/api/issues";
import { useFindUser } from "@/api/members";
import { useReleases, useSprints } from "@/api/planning";
import { canWriteProject } from "@/api/projects";
import type { Issue } from "@/api/types";
import { ErrorState } from "@/components/error-state";
import { ScrollArea } from "@/components/layout";
import { ListSkeleton } from "@/components/skeletons";
import { Button } from "@/components/ui/button";
import { Sheet, SheetContent, SheetHeader, SheetTitle } from "@/components/ui/sheet";
import { Toggle } from "@/components/ui/toggle";
import { Tooltip, TooltipContent, TooltipTrigger } from "@/components/ui/tooltip";
import {
  CutOffNotice,
  DisplayMenu,
  DisplaySwitch,
  hasFilters,
  IssueToolbar,
  openNewIssue,
  useIssueFilters,
} from "@/features/issues";
import { calendarQuery } from "@/features/issues/views";
import { TopBar, useProject, useWorkspace } from "@/features/shell";
import { useShortcut } from "@/hooks/use-shortcut";
import { useToday } from "@/hooks/use-today";
import { useWeekStart } from "@/hooks/use-week-start";
import { useWidth } from "@/hooks/use-width";
import { t } from "@/i18n";
import { formatNumber, parseDay } from "@/lib/format";
import { persisted } from "@/lib/persisted";
import { cn } from "@/lib/utils";
import type { DayContext } from "../calendar/day-cell";
import { MonthList, WeekList } from "../calendar/day-list";
import { type DragData, DraggedEntry, focusName, rangeText } from "../calendar/entry";
import { MonthView } from "../calendar/month-view";
import { Nothing } from "../calendar/nothing";
import { dayAfter, PeriodTitle, turned, type View, weeksOf } from "../calendar/period";
import { PeriodButton } from "../calendar/period-button";
import { Undated } from "../calendar/side";
import { WeekView } from "../calendar/week-view";
import { daySpan, nearestDay, weekBars } from "../calendar-model";
import { DateNav } from "../date-nav";
import { type DateChange, DatesDialog } from "../dates-dialog";
import { TimeLead } from "../time-lead";
import { type Mode, shifted } from "../timeline-model";

const storedView = persisted<string>("calendar-view", "");
const storedSide = persisted("calendar-side", true);
const showDone = persisted("calendar-done", true);
const showPlans = persisted("calendar-plans", true);
/** An epic runs for weeks above the issues that are its content, so it shows only when asked for. */
const showEpics = persisted("calendar-epics", false);

/** The widths of the content area from which there is a grid, and room for a column beside it. */
const gridWidth = 576;
const sideWidth = 896;

const steps: Record<string, number> = { ArrowLeft: -1, ArrowRight: 1, ArrowUp: -7, ArrowDown: 7 };

interface Drag extends DragData {
  /** The day the pointer was on when the drag began. */
  origin: string | undefined;
}

const daysBetween = (from: string, to: string) =>
  differenceInCalendarDays(parseDay(to), parseDay(from));

/** The dates after dropping on a day, or null when nothing would change. */
function dropped({ issue, mode, origin }: Drag, day: string): DateChange | null {
  const span = daySpan(issue);
  // An issue without dates takes this one day.
  if (!span) return { id: issue.id, start_date: day, due_date: day };
  const anchor = mode === "start" ? span[0] : mode === "end" ? span[1] : (origin ?? span[1]);
  const by = daysBetween(anchor, day);
  return by === 0 ? null : shifted(issue, mode, by);
}

/** The day under the pointer where a drag began. Entries lie above the days they cover. */
function dayUnder({ activatorEvent }: DragStartEvent): string | undefined {
  const point =
    activatorEvent instanceof MouseEvent
      ? activatorEvent
      : (activatorEvent as TouchEvent).touches?.[0];
  if (!point) return undefined;
  return document
    .elementsFromPoint(point.clientX, point.clientY)
    .map((element) => element.closest("[data-date]")?.getAttribute("data-date"))
    .find((day) => day != null);
}

export default function CalendarRoute() {
  const workspace = useWorkspace();
  const project = useProject();
  const today = useToday();
  const weekStartsOn = useWeekStart();
  const area = useRef<HTMLDivElement>(null);
  const width = useWidth(area);
  const wide = width >= gridWidth;
  // A month needs room, so a week comes first on a phone.
  const view: View =
    (storedView.use() || (wide || width === 0 ? "month" : "week")) === "week" ? "week" : "month";
  const sideOpen = storedSide.use();
  const sideFits = width >= sideWidth;
  const sideShown = sideFits && sideOpen;
  const [sheet, setSheet] = useState(false);
  const done = showDone.use();
  const plans = showPlans.use();

  // The one day the keyboard is at. It decides which month or week is shown.
  const [cursor, setCursor] = useState(today);
  const [listed, setListed] = useState<string | null>(null);
  const [pinned, setPinned] = useState<string>();
  const [planning, setPlanning] = useState<Issue | null>(null);
  const [announcement, setAnnouncement] = useState("");
  const [drag, setDrag] = useState<Drag | null>(null);
  const [over, setOver] = useState<string>();
  const focusDay = useRef(false);
  const focusEntry = useRef<string | null>(null);
  const keysId = useId();

  const { filters, setFilters } = useIssueFilters();
  // Whoever filters by type wants to see that type.
  const epics = showEpics.use();
  const withEpics = epics || filters.type_id !== undefined;
  const issues = useIssues(workspace.id, calendarQuery(project, filters));
  const allSprints = useSprints(project.sprints_enabled ? project.id : undefined).data;
  const allReleases = useReleases(project.id).data;
  const user = useFindUser(workspace.id);
  const reschedule = useUpdateIssue();
  // A finger scrolls, and drags only after it rests on an entry.
  const sensors = useSensors(
    useSensor(MouseSensor, { activationConstraint: { distance: 4 } }),
    useSensor(TouchSensor, { activationConstraint: { delay: 250, tolerance: 8 } }),
  );
  const writable = canWriteProject(project);

  const weeks = weeksOf(cursor, view, weekStartsOn);
  const days = weeks.flat();
  const first = days[0] as string;
  const last = days.at(-1) as string;
  const inView = (day: string) =>
    view === "month" ? day.slice(0, 7) === cursor.slice(0, 7) : day >= first && day <= last;

  const loaded = issues.data?.items;
  const { dated, undated } = useMemo(() => {
    const above = new Set(
      project.types.filter((type) => type.level === "epic").map((type) => type.id),
    );
    const all = (loaded ?? []).filter((issue) => withEpics || !above.has(issue.type_id));
    return {
      dated: all.filter((issue) => daySpan(issue) && (done || issue.resolved_at === null)),
      undated: all.filter((issue) => !daySpan(issue) && issue.resolved_at === null),
    };
  }, [loaded, done, withEpics, project.types]);
  /** The issues that touch the days on screen, and those of each day. */
  const { visible, byDay } = useMemo(() => {
    const shown = dated.filter((issue) => {
      const [start, end] = daySpan(issue) as [string, string];
      return start <= last && end >= first;
    });
    const all = new Map<string, Issue[]>();
    for (let day = first; day <= last; day = dayAfter(day, 1)) {
      all.set(
        day,
        weekBars(shown, [day]).map(({ issue }) => issue),
      );
    }
    return { visible: shown, byDay: all };
  }, [dated, first, last]);
  const sprints = plans ? (allSprints ?? []) : [];
  const releases = plans ? (allReleases ?? []).filter(({ state }) => state !== "archived") : [];
  const statuses = new Map(project.statuses.map((status) => [status.id, status]));
  const status = (issue: Issue) => statuses.get(issue.status_id);

  const setView = (next: View) => {
    storedView.set(next);
    setListed(null);
  };
  const goTo = (day: string) => {
    setPinned(undefined);
    setListed(null);
    setCursor(day);
  };
  useShortcut("monthView", () => setView("month"));
  useShortcut("weekView", () => setView("week"));

  // The focus follows the day that the keys moved to.
  useEffect(() => {
    if (!focusDay.current) return;
    focusDay.current = false;
    area.current?.querySelector<HTMLElement>(`[data-day-button="${cursor}"]`)?.focus();
  }, [cursor]);

  const moveDay = (key: string, from: string): boolean => {
    const column = days.indexOf(from) % 7;
    const next =
      steps[key] !== undefined
        ? dayAfter(from, steps[key])
        : key === "PageUp" || key === "PageDown"
          ? turned(from, view, key === "PageUp" ? -1 : 1)
          : key === "Home" || key === "End"
            ? dayAfter(from, key === "Home" ? -column : 6 - column)
            : null;
    if (next === null) return false;
    focusDay.current = true;
    if (next !== cursor) goTo(next);
    return true;
  };
  const onDayKey = (event: KeyboardEvent, day: string) => {
    if (event.shiftKey || event.metaKey || event.ctrlKey || event.altKey) return;
    if (moveDay(event.key, day)) event.preventDefault();
  };
  // Arrows also start in the calendar while nothing else has the focus.
  const onPageKey = useEffectEvent((event: globalThis.KeyboardEvent) => {
    const free =
      document.activeElement === document.body || document.activeElement?.id === "content";
    if (!wide || !free || event.defaultPrevented || steps[event.key] === undefined) return;
    if (event.shiftKey || event.metaKey || event.ctrlKey || event.altKey) return;
    event.preventDefault();
    area.current?.querySelector<HTMLElement>(`[data-day-button="${cursor}"]`)?.focus();
  });
  useEffect(() => {
    const listener = (event: globalThis.KeyboardEvent) => onPageKey(event);
    window.addEventListener("keydown", listener);
    return () => window.removeEventListener("keydown", listener);
  }, []);

  const save = (issue: Issue, next: DateChange) => {
    if (!writable) return;
    setPinned(issue.id);
    reschedule.mutate(next);
    const span = daySpan({ ...issue, ...next });
    if (!span) return;
    setAnnouncement(
      t("planning.calendar.moved", { key: issue.key, date: rangeText(span[0], span[1]) }),
    );
  };

  const onEntryKey = (event: KeyboardEvent, issue: Issue) => {
    const step = steps[event.key];
    if (!event.shiftKey || event.metaKey || step === undefined || !writable) return;
    event.preventDefault();
    const mode: Mode = event.altKey ? "end" : event.ctrlKey ? "start" : "move";
    const next = shifted(issue, mode, step);
    const moved = { ...issue, ...next };
    const span = daySpan(moved);
    if (!span) return;
    focusEntry.current = focusName(moved);
    // The view follows an issue that leaves it, so the focus is not lost.
    const changed = mode === "end" ? span[1] : span[0];
    if (!inView(changed)) setCursor(changed);
    save(issue, next);
  };

  const create = writable
    ? (day?: string) => {
        setListed(null);
        void openNewIssue({ projectId: project.id, startDate: day, dueDate: day }).then(
          (issue) => issue && setPinned(issue.id),
        );
      }
    : undefined;

  const change = drag && over ? dropped(drag, over) : null;
  const context: DayContext = {
    today,
    cursor,
    preview: drag && change ? daySpan({ ...drag.issue, ...change }) : null,
    listed,
    onList: setListed,
    onCreate: create,
    onKeyDown: onDayKey,
    issuesOf: (day) => byDay.get(day) ?? [],
    entries: {
      writable,
      today,
      status,
      user,
      keysId,
      onKeyDown: onEntryKey,
      focus: focusEntry,
    },
  };

  const nearest = visible.length > 0 ? null : nearestDay(dated, first, last);
  const shown = { issues: visible, sprints, releases, context };
  const busy = useMemo(() => {
    const found = new Set<string>();
    for (const issue of dated) {
      const [start, end] = daySpan(issue) as [string, string];
      // Long issues would put a dot below every day, so only their last day counts.
      found.add(end);
      if (start === end) found.add(start);
    }
    return found;
  }, [dated]);

  const sideList = (draggable: boolean) => (
    <Undated
      issues={undated}
      filtered={hasFilters(filters)}
      status={status}
      writable={writable}
      draggable={draggable}
      onPlan={setPlanning}
    />
  );

  const undatedSwitch = (
    <Tooltip>
      {/* The state of the tooltip would take the place of that of the toggle. */}
      <TooltipTrigger asChild>
        <span className="flex">
          <Toggle
            // The same surface as the search and the filter beside it have when they are in use.
            className="gap-1.5 border-0 px-2 data-[state=off]:text-foreground data-[state=on]:bg-foreground/10 dark:data-[state=on]:bg-foreground/20"
            pressed={sideFits ? sideOpen : sheet}
            aria-label={t("planning.calendar.showUndated")}
            onPressedChange={(next) => (sideFits ? storedSide.set(next) : setSheet(next))}
          >
            <CalendarOff aria-hidden="true" />
            {/* The open list says the number itself. */}
            {!sideShown && undated.length > 0 && (
              <span className="text-muted-foreground tabular-nums">
                {formatNumber(undated.length)}
              </span>
            )}
          </Toggle>
        </span>
      </TooltipTrigger>
      <TooltipContent>{t("planning.calendar.showUndated")}</TooltipContent>
    </Tooltip>
  );
  const [from, to] = view === "month" ? [cursor, cursor] : [first, last];
  const lead = (
    <TimeLead
      title={
        <PeriodButton
          day={cursor}
          today={today}
          weekStartsOn={weekStartsOn}
          hasIssues={(day) => busy.has(day)}
          shown={view === "week" ? [first, last] : undefined}
          onSelect={goTo}
        >
          {/* A week in two months has two names, which are short so that the arrows stay in place. */}
          <PeriodTitle from={from} to={to} short={from.slice(0, 7) !== to.slice(0, 7)} />
        </PeriodButton>
      }
      nav={
        <DateNav
          labels={{
            group: t("planning.calendar.time"),
            previous: t(
              view === "month"
                ? "planning.calendar.previousMonth"
                : "planning.calendar.previousWeek",
            ),
            next: t(
              view === "month" ? "planning.calendar.nextMonth" : "planning.calendar.nextWeek",
            ),
          }}
          todayInView={inView(today)}
          onPrevious={() => goTo(turned(cursor, view, -1))}
          onToday={() => goTo(today)}
          onNext={() => goTo(turned(cursor, view, 1))}
        />
      }
      view={view}
      views={[
        { value: "month", label: t("planning.calendar.month") },
        { value: "week", label: t("planning.calendar.week") },
      ]}
      label={t("planning.calendar.view")}
      onView={setView}
    />
  );
  const nothing = loaded && (
    <Nothing
      floating={wide}
      none={dated.length === 0}
      filtered={hasFilters(filters)}
      writable={writable}
      view={view}
      nearest={nearest}
      onGoTo={goTo}
      onClear={() => setFilters({})}
      onOpenList={
        undated.length > 0 && !sideShown
          ? () => (sideFits ? storedSide.set(true) : setSheet(true))
          : undefined
      }
    />
  );

  return (
    <>
      <TopBar
        title={t("common.nav.calendar")}
        actions={
          create && (
            <Button aria-keyshortcuts="C" onClick={() => create()}>
              <Plus aria-hidden="true" />
              {t("issues.create.title")}
            </Button>
          )
        }
      />
      <IssueToolbar
        workspaceId={workspace.id}
        projectId={project.id}
        filters={filters}
        onChange={setFilters}
        lead={lead}
        beside={undatedSwitch}
        display={
          <DisplayMenu quiet>
            <DisplaySwitch
              label={t("planning.calendar.showDone")}
              checked={done}
              onChange={showDone.set}
            />
            <DisplaySwitch
              label={t("planning.calendar.showPlans")}
              checked={plans}
              onChange={showPlans.set}
            />
            <DisplaySwitch
              label={t("planning.calendar.showEpics")}
              checked={epics}
              onChange={showEpics.set}
            />
          </DisplayMenu>
        }
      />
      <CutOffNotice list={issues.data} />
      <p className="sr-only" aria-live="polite">
        {announcement}
      </p>
      {writable && (
        <p id={keysId} hidden>
          {t("planning.dates.keys")}
        </p>
      )}
      <DndContext
        sensors={sensors}
        collisionDetection={pointerWithin}
        onDragStart={(event) => {
          const data = event.active.data.current as DragData;
          setListed(null);
          setDrag({ ...data, origin: dayUnder(event) });
        }}
        onDragOver={(event) => setOver(event.over ? String(event.over.id) : undefined)}
        onDragCancel={() => {
          setDrag(null);
          setOver(undefined);
        }}
        onDragEnd={(event: DragEndEvent) => {
          const next = drag && event.over ? dropped(drag, String(event.over.id)) : null;
          if (drag && next) save(drag.issue, next);
          setDrag(null);
          setOver(undefined);
        }}
      >
        <div ref={area} className="flex min-h-0 flex-1">
          <div className="flex min-w-0 flex-1 flex-col">
            {issues.isError ? (
              <ErrorState error={issues.error} onRetry={() => void issues.refetch()} />
            ) : width === 0 ? null : wide ? (
              <div className="relative flex min-h-0 flex-1 flex-col">
                <div
                  key={view}
                  className={cn(
                    "min-h-0 flex-1 overflow-y-auto overflow-x-hidden overscroll-contain",
                    // The days end on the edge of the bar above, or at the list beside them.
                    sideShown ? "[--end:0px]" : "[--end:calc(var(--gutter)-1px)]",
                  )}
                >
                  {view === "month" ? (
                    <MonthView
                      weeks={weeks}
                      month={parseDay(cursor).getMonth()}
                      pinned={pinned}
                      onWeek={(day) => {
                        setView("week");
                        setCursor(day);
                      }}
                      {...shown}
                    />
                  ) : (
                    <WeekView days={days} {...shown} />
                  )}
                </div>
                {nothing}
              </div>
            ) : (
              <ScrollArea>
                {nothing}
                {issues.isPending ? (
                  <ListSkeleton />
                ) : view === "week" ? (
                  <WeekList days={days} {...shown} />
                ) : (
                  <MonthList
                    day={cursor}
                    weekStartsOn={weekStartsOn}
                    hasIssues={(day) => busy.has(day)}
                    onSelect={goTo}
                    {...shown}
                  />
                )}
              </ScrollArea>
            )}
          </div>
          {sideShown && (
            <aside
              aria-label={t("planning.calendar.undated")}
              className="flex w-80 shrink-0 flex-col px-(--gutter) pb-4"
            >
              {loaded && sideList(true)}
            </aside>
          )}
        </div>
        {createPortal(
          <DragOverlay dropAnimation={null}>
            {drag?.mode === "move" && (
              <DraggedEntry issue={drag.issue} status={status(drag.issue)} />
            )}
          </DragOverlay>,
          document.body,
        )}
        <Sheet open={sheet && !sideFits} onOpenChange={setSheet}>
          <SheetContent side="right" className="gap-0" aria-describedby={undefined}>
            <SheetHeader className="sr-only">
              <SheetTitle>{t("planning.calendar.undated")}</SheetTitle>
            </SheetHeader>
            <div className="flex min-h-0 flex-1 flex-col px-(--gutter) pt-2.5 pb-(--gutter)">
              {sideList(false)}
            </div>
          </SheetContent>
        </Sheet>
      </DndContext>
      <DatesDialog
        issue={planning}
        onClose={() => setPlanning(null)}
        onSave={(next) => {
          if (planning) save(planning, next);
        }}
      />
    </>
  );
}
