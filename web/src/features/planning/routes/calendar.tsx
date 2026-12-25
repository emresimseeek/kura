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
import {
  type KeyboardEvent,
  useCallback,
  useEffect,
  useEffectEvent,
  useId,
  useMemo,
  useRef,
  useState,
} from "react";
import { createPortal } from "react-dom";
import { useAccount } from "@/api/account";
import { useIssues, useUpdateIssue } from "@/api/issues";
import { useFindUser } from "@/api/members";
import { useReleases, useSprints } from "@/api/planning";
import { canWriteProject } from "@/api/projects";
import type { Issue } from "@/api/types";
import { ErrorState } from "@/components/error-state";
import {
  cancelActiveGlide,
  glideDroppedCard,
  LiftedOverlay,
  type OverlayMotionHandle,
} from "@/components/lifted-overlay";
import { Sheet, SheetContent, SheetHeader, SheetTitle } from "@/components/ui/sheet";
import { Tooltip, TooltipContent, TooltipTrigger } from "@/components/ui/tooltip";
import {
  CutOffNotice,
  DisplayMenu,
  DisplaySwitch,
  hasFilters,
  IssueToolbar,
  openNewIssue,
  useEpics,
  useIssueFilters,
} from "@/features/issues";
import { calendarQuery } from "@/features/issues/views";
import { TopBar, useProject, useWorkspace } from "@/features/shell";
import { useShortcut } from "@/hooks/use-shortcut";
import { useToday } from "@/hooks/use-today";
import { useWeekStart } from "@/hooks/use-week-start";
import { useWidth } from "@/hooks/use-width";
import { getLocale, t } from "@/i18n";
import { formatNumber, parseDay } from "@/lib/format";
import { persisted } from "@/lib/persisted";
import { cn } from "@/lib/utils";
import type { DayContext } from "../calendar/day-cell";
import type { EpicNames } from "../calendar/day-line";
import {
  besidePointer,
  type DragData,
  DraggedEntry,
  focusName,
  rangeText,
} from "../calendar/entry";
import {
  calendarEnd,
  calendarSideClass,
  gridWidth,
  sideWidth,
  storedSide,
  storedView,
} from "../calendar/layout";
import { MonthView } from "../calendar/month-view";
import { Nothing } from "../calendar/nothing";
import { dayAfter, PeriodTitle, turned, type View, weeksOf } from "../calendar/period";
import { PeriodButton } from "../calendar/period-button";
import { PhoneMonth } from "../calendar/phone-month";
import { Undated } from "../calendar/side";
import { issueLine, type Section, sectionsOf, sectionWork } from "../calendar/week-lines";
import { WorkLines } from "../calendar/work-lines";
import { daySpan, nearestDay, weekBars } from "../calendar-model";
import { DateNav } from "../date-nav";
import { type DateChange, DatesDialog } from "../dates-dialog";
import {
  CalendarSideSkeleton,
  MonthSkeleton,
  PhoneMonthSkeleton,
  UndatedToggle,
  WeekSkeleton,
} from "../skeletons";
import { TimeLead } from "../time-lead";
import { dateStep, dueOn, shifted } from "../timeline-model";
import { useWork } from "../use-work";
import { epicFinder, type Work, workByDay, workOf } from "../work";

const showDone = persisted("calendar-done", true);
const showPlans = persisted("calendar-plans", true);
/** An epic runs for weeks above the issues that are its content, so it shows only when asked for. */
const showEpics = persisted("calendar-epics", false);

const steps: Record<string, number> = { ArrowLeft: -1, ArrowRight: 1, ArrowUp: -7, ArrowDown: 7 };

interface Drag extends DragData {
  id: string;
  /** The day the pointer was on when the drag began. */
  origin: string | undefined;
}

const daysBetween = (from: string, to: string) =>
  differenceInCalendarDays(parseDay(to), parseDay(from));

/** The dates after dropping on a day of the month, or null when nothing would change. */
function dropped({ issue, mode, origin }: Drag, day: string): DateChange | null {
  const span = daySpan(issue);
  if (!span) return dueOn(issue, day);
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

/** "14:20" where the person is. */
function clockReader(timeZone: string): (timestamp: number) => string {
  const options = { hour: "numeric", minute: "2-digit" } as const;
  let format: Intl.DateTimeFormat;
  try {
    format = new Intl.DateTimeFormat(getLocale(), { ...options, timeZone });
  } catch {
    // The server can know a zone that this browser does not.
    format = new Intl.DateTimeFormat(getLocale(), options);
  }
  return (timestamp) => format.format(timestamp);
}

const noIssues: Issue[] = [];
const weekOf = (first: string) => Array.from({ length: 7 }, (_, by) => dayAfter(first, by));

export default function CalendarRoute() {
  const workspace = useWorkspace();
  const project = useProject();
  const today = useToday();
  const weekStartsOn = useWeekStart();
  const area = useRef<HTMLDivElement>(null);
  const width = useWidth(area);
  const wide = width >= gridWidth;
  const view: View = storedView.use() === "month" ? "month" : "week";
  const sideOpen = storedSide.use();
  const sideFits = width >= sideWidth;
  const sideShown = sideFits && sideOpen;
  const [sheet, setSheet] = useState(false);
  const done = showDone.use();
  const plans = showPlans.use();

  // The one day the keyboard is at. It decides which month or week is shown.
  const [cursor, setCursor] = useState(today);
  /** The line of the week it is at, when that is not the one of the day. */
  const [line, setLine] = useState<string | null>(null);
  /** The lines that were opened or closed by hand. They stay so while the weeks turn. */
  const [opened, setOpened] = useState<ReadonlyMap<string, boolean>>(new Map());
  const [listed, setListed] = useState<string | null>(null);
  const [pinned, setPinned] = useState<string>();
  const [planning, setPlanning] = useState<Issue | null>(null);
  const [announcement, setAnnouncement] = useState("");
  const [drag, setDrag] = useState<Drag | null>(null);
  const [over, setOver] = useState<string>();
  const overlayMotion = useRef<OverlayMotionHandle>(null);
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
  const counted = useMemo(() => {
    const above = new Set(
      project.types.filter((type) => type.level === "epic").map((type) => type.id),
    );
    return loaded?.filter((issue) => withEpics || !above.has(issue.type_id)) ?? noIssues;
  }, [loaded, withEpics, project.types]);
  const undated = useMemo(
    () => counted.filter((issue) => !daySpan(issue) && issue.resolved_at === null),
    [counted],
  );
  const all = useWork(project, counted);
  const works = useMemo(
    () => (done ? all : all.filter(({ group }) => group !== "done")),
    [all, done],
  );
  /** For the month: open issues across their days, and what was finished on each day. */
  const { dated, doneOn } = useMemo(
    () => ({
      dated: works.flatMap(({ group, span, issue }) => (group !== "done" && span ? [issue] : [])),
      doneOn: workByDay(works.filter(({ group }) => group === "done")),
    }),
    [works],
  );
  const inMonth = view === "month" && wide;
  /** The issues of the month that touch the days on screen, and all of each day. */
  const { visible, byDay } = useMemo(() => {
    const shown = inMonth
      ? dated.filter((issue) => {
          const [start, end] = daySpan(issue) as [string, string];
          return start <= last && end >= first;
        })
      : [];
    const found = new Map<string, Issue[]>();
    for (let day = first; inMonth && day <= last; day = dayAfter(day, 1)) {
      const finished = (doneOn.get(day) ?? []).map(({ issue }) => issue);
      found.set(day, [...weekBars(shown, [day]).map(({ issue }) => issue), ...finished]);
    }
    return { visible: shown, byDay: found };
  }, [dated, doneOn, inMonth, first, last]);
  /** The lines of the week, or that of the chosen day below the small month of a phone. */
  const sections = useMemo(
    () => (view === "week" ? sectionsOf(works, weekOf(first), today) : sectionsOf(works, [cursor])),
    [works, view, first, today, cursor],
  );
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
    setLine(null);
    setCursor(day);
  };
  useShortcut("monthView", () => setView("month"));
  useShortcut("weekView", () => setView("week"));

  // The focus follows the day that the keys moved to in the month.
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
    area.current?.querySelector<HTMLElement>(`[data-stop], [data-day-button="${cursor}"]`)?.focus();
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
    const step = dateStep(event);
    if (!step || !writable) return;
    event.preventDefault();
    const next = shifted(issue, step.mode, step.by);
    const moved = { ...issue, ...next };
    const span = daySpan(moved);
    if (!span) return;
    focusEntry.current = focusName(moved);
    // The view follows an issue that leaves it, so the focus is not lost.
    const changed = step.mode === "end" ? span[1] : span[0];
    if (!inView(changed)) setCursor(changed);
    save(issue, next);
  };

  const toggle = (id: string, open: boolean) =>
    setOpened((before) => (before.get(id) === open ? before : new Map(before).set(id, open)));
  /** The same keys on a line. The day the issue goes to opens, so that the focus can stay on it. */
  const onWorkKey = (event: KeyboardEvent, { issue, group, span }: Work, section: Section) => {
    const step = dateStep(event);
    if (!step) return false;
    if (!writable || group === "done" || !span) return true;
    const next = shifted(issue, step.mode, step.by);
    const moved = { ...issue, ...next };
    const place = workOf(moved, {
      today,
      dayOf: () => today,
      category: () => status(issue)?.category,
    });
    focusEntry.current = focusName(moved);
    setLine(issueLine(issue));
    if (place.long && place.span) {
      toggle("long", true);
      if (place.span[0] > last || place.span[1] < first) setCursor(place.span[0]);
    } else if (place.day && !(section.id === "earlier" && place.overdue && place.day < first)) {
      toggle(place.day, true);
      setCursor(place.day);
    }
    save(issue, next);
    return true;
  };

  const create = writable
    ? (day?: string) => {
        setListed(null);
        void openNewIssue({ projectId: project.id, startDate: day, dueDate: day }).then(
          (issue) => issue && setPinned(issue.id),
        );
      }
    : undefined;

  /** In the month a drag moves the days, and on a line it says on which one the issue is due. */
  const droppedOn = (taken: Drag, day: string) =>
    inMonth ? dropped(taken, day) : dueOn(taken.issue, day);
  const change = drag && over ? droppedOn(drag, over) : null;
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

  /** The days that have something, for the dots of the small month and the way out of empty days. */
  const { spans, busy } = useMemo(() => {
    const open = inMonth
      ? dated.map((issue) => daySpan(issue) as [string, string])
      : works.flatMap(({ group, day, span, long }): [string, string][] =>
          group === "done" ? [] : day ? [[day, day]] : long && span ? [span] : [],
        );
    const finished = [...doneOn.keys()].map((day): [string, string] => [day, day]);
    const every = [...open, ...finished];
    // Long work would put a dot below every day, so only its last day counts.
    return { spans: every, busy: new Set(every.map(([, end]) => end)) };
  }, [dated, works, doneOn, inMonth]);
  const free = !spans.some(([start, end]) => start <= last && end >= first);
  const empty =
    free && (view === "month" || sections.every((own) => sectionWork(own).length === 0));
  const nearest = empty ? nearestDay(spans, first, last) : null;

  const epicItems = useEpics(workspace.id, project).data?.items;
  const epicNames = useMemo((): EpicNames => {
    const known = epicItems ?? noIssues;
    const titles = new Map(known.map((epic) => [epic.id, epic.title]));
    const find = epicFinder(loaded ?? noIssues, known);
    // An epic that is shown itself counts as its own.
    return {
      of: (issue) => (titles.has(issue.id) ? issue.id : find(issue)),
      title: (id) => titles.get(id),
    };
  }, [epicItems, loaded]);
  const { time_zone: timeZone } = useAccount();
  const clock = useMemo(() => clockReader(timeZone), [timeZone]);
  const nothing = loaded && empty && (
    <Nothing
      floating={inMonth}
      narrow={!wide}
      none={spans.length === 0}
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

  // Today is open at first, and below the small month the one day there is.
  const openFirst = useCallback(
    ({ id }: Section) => id === today || (view === "month" && id !== "long"),
    [today, view],
  );
  const lines = (
    <WorkLines
      key={view}
      sections={sections}
      opened={opened}
      first={openFirst}
      onToggle={toggle}
      cursor={cursor}
      line={line}
      onLine={(id, day) => {
        setLine(id);
        if (day) setCursor(day);
      }}
      target={change ? over : undefined}
      dragged={drag?.issue.id}
      sprintsOf={(day) =>
        // A sprint has its name on its first day in view.
        sprints.filter(
          ({ start_date: start, end_date: end }) =>
            start && end && start <= day && end >= day && (start === day || day === first),
        )
      }
      releasesOf={(day) => releases.filter(({ release_date }) => release_date === day)}
      epics={epicNames}
      onCreate={create}
      onDates={onWorkKey}
      row={{
        writable,
        today,
        status,
        user,
        clock,
        keysId,
        focus: focusEntry,
        onEdit: setPlanning,
      }}
      above={
        view === "month" && (
          <PhoneMonth
            day={cursor}
            today={today}
            weekStartsOn={weekStartsOn}
            hasIssues={(day) => busy.has(day)}
            onSelect={goTo}
          />
        )
      }
      below={nothing}
    />
  );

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
          <UndatedToggle
            pressed={sideFits ? sideOpen : sheet}
            onPressedChange={(next) => (sideFits ? storedSide.set(next) : setSheet(next))}
          >
            {/* The open list says the number itself. */}
            {!sideShown && undated.length > 0 && (
              <span className="text-muted-foreground tabular-nums">
                {formatNumber(undated.length)}
              </span>
            )}
          </UndatedToggle>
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
  return (
    <>
      <TopBar title={t("common.nav.calendar")} />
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
          cancelActiveGlide();
          const data = event.active.data.current as DragData;
          setListed(null);
          setDrag({ ...data, id: String(event.active.id), origin: dayUnder(event) });
        }}
        onDragOver={(event) => setOver(event.over ? String(event.over.id) : undefined)}
        onDragCancel={() => {
          const snapshot = drag?.mode === "move" ? overlayMotion.current?.read() : null;
          if (drag && snapshot) {
            const dragId = drag.id;
            glideDroppedCard({
              id: dragId,
              snapshot,
              kind: "cancel",
              findTarget: () =>
                document.querySelector<HTMLElement>(`[data-drag-id="${CSS.escape(dragId)}"]`),
            });
          }
          setDrag(null);
          setOver(undefined);
        }}
        onDragEnd={(event: DragEndEvent) => {
          const next = drag && event.over ? droppedOn(drag, String(event.over.id)) : null;
          const snapshot = drag?.mode === "move" ? overlayMotion.current?.read() : null;
          if (drag && next) save(drag.issue, next);
          if (drag && snapshot) {
            const dragId = drag.id;
            const issueId = drag.issue.id;
            const moved = Boolean(next);
            const expectedStart = next
              ? next.start_date === ""
                ? ""
                : (next.start_date ?? drag.issue.start_date ?? "")
              : (drag.issue.start_date ?? "");
            const expectedDue = next
              ? next.due_date === ""
                ? ""
                : (next.due_date ?? drag.issue.due_date ?? "")
              : (drag.issue.due_date ?? "");
            glideDroppedCard({
              id: dragId,
              snapshot,
              kind: moved ? "drop" : "unchanged",
              findTarget: () =>
                moved
                  ? document.querySelector<HTMLElement>(
                      `[data-drag-id^="${CSS.escape(issueId)}:"][data-start="${CSS.escape(expectedStart)}"][data-due="${CSS.escape(expectedDue)}"]`,
                    )
                  : document.querySelector<HTMLElement>(`[data-drag-id="${CSS.escape(dragId)}"]`),
              isInExpectedCell: (el) =>
                el.getAttribute("data-start") === expectedStart &&
                el.getAttribute("data-due") === expectedDue,
              morph: moved && drag.loose ? "fade" : "exact",
            });
          }
          setDrag(null);
          setOver(undefined);
        }}
      >
        <div ref={area} className="flex min-h-0 flex-1">
          <div className="flex min-w-0 flex-1 flex-col">
            {issues.isError ? (
              <ErrorState error={issues.error} onRetry={() => void issues.refetch()} />
            ) : width === 0 ? null : inMonth ? (
              <div className="relative flex min-h-0 flex-1 flex-col">
                <div
                  className={cn(
                    "min-h-0 flex-1 overflow-y-auto overflow-x-hidden overscroll-contain",
                    calendarEnd(sideShown),
                  )}
                >
                  {issues.isPending ? (
                    <MonthSkeleton day={cursor} />
                  ) : (
                    <MonthView
                      weeks={weeks}
                      month={parseDay(cursor).getMonth()}
                      issues={visible}
                      doneOn={(day) => doneOn.get(day) ?? []}
                      sprints={sprints}
                      releases={releases}
                      pinned={pinned}
                      context={context}
                      onWeek={(day) => {
                        setView("week");
                        goTo(day);
                      }}
                    />
                  )}
                </div>
                {nothing}
              </div>
            ) : issues.isPending ? (
              view === "week" ? (
                <WeekSkeleton day={cursor} />
              ) : (
                <PhoneMonthSkeleton day={cursor} />
              )
            ) : (
              lines
            )}
          </div>
          {sideShown && (
            <aside aria-label={t("planning.calendar.undated")} className={calendarSideClass}>
              {issues.isPending ? <CalendarSideSkeleton /> : loaded && sideList(true)}
            </aside>
          )}
        </div>
        {createPortal(
          <DragOverlay dropAnimation={null} transition="none" modifiers={[besidePointer]}>
            {drag?.mode === "move" && (
              <LiftedOverlay motionRef={overlayMotion} className="rounded-sm">
                <DraggedEntry issue={drag.issue} status={status(drag.issue)} loose={drag.loose} />
              </LiftedOverlay>
            )}
          </DragOverlay>,
          document.body,
        )}
        <Sheet open={sheet && !sideFits} onOpenChange={setSheet}>
          <SheetContent side="right" className="gap-0" aria-describedby={undefined}>
            <SheetHeader className="sr-only">
              <SheetTitle>{t("planning.calendar.undated")}</SheetTitle>
            </SheetHeader>
            <div className="flex min-h-0 flex-1 flex-col px-(--gutter) pt-2 pb-(--gutter)">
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
