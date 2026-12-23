import { useVirtualizer } from "@tanstack/react-virtual";
import {
  type CSSProperties,
  type FocusEvent,
  type KeyboardEvent,
  type PointerEvent,
  type ReactNode,
  useCallback,
  useEffect,
  useId,
  useLayoutEffect,
  useMemo,
  useRef,
  useState,
} from "react";
import { useProjectLinks } from "@/api/issues";
import { useFindUser } from "@/api/members";
import { canWriteProject } from "@/api/projects";
import type { Issue, ProjectDetail, Release, Sprint } from "@/api/types";
import { GroupHeader } from "@/components/layout";
import { useToday } from "@/hooks/use-today";
import { useWeekStart } from "@/hooks/use-week-start";
import { t } from "@/i18n";
import { persisted } from "@/lib/persisted";
import { cn } from "@/lib/utils";
import type { DateChange } from "../dates-dialog";
import { dateStep, type Mode, shifted } from "../timeline-model";
import type { EpicWork } from "../work";
import { textRoom } from "./bar";
import { type BlockingLine, BlockingLines } from "./blocking-lines";
import { DateBubble } from "./date-bubble";
import { startDayDrag } from "./day-drag";
import { TimelineHead } from "./head";
import { TimelineIntro } from "./intro";
import {
  epicHeight,
  headHeight,
  headingGround,
  introHeight,
  namesStore,
  namesWidth,
  plansHeight,
  rowHeight,
} from "./layout";
import { NamesEdge } from "./names-edge";
import { Numbers } from "./numbers";
import { Plans, ReleaseLines } from "./plans";
import { barAt, EpicLine, IssueLine, type RowActions } from "./row";
import {
  blockingPairs,
  datesOf,
  daysOf,
  type HeldWork,
  type IssueRow,
  type Row,
  type RowOptions,
  shiftSpan,
  timelineRows,
} from "./rows";
import {
  clickLength,
  dayNumber,
  dayText,
  dayWidthStore,
  periodStart,
  placeAt,
  rangeOf,
  type Span,
  stepOf,
  ticks,
  zoomAt,
} from "./scale";
import { ScaleHead, ScaleLines } from "./scale-head";
import { PlansSkeleton, SummaryLine, SummarySkeleton, TimelineRowsSkeleton } from "./skeleton";
import { inSummary, type OpenGroup, Summary } from "./summary";
import { useTimeView } from "./use-time-view";

/** The IDs of folded epics, and of the projects whose issues below none are folded. */
const foldedStore = persisted<string[]>("timeline-folded", []);
/** Null until somebody chooses. */
const undatedStore = persisted<boolean | null>("timeline-undated-open", null);
/** So many folded epics are remembered, the latest ones. */
const mostFolded = 500;
const noneFolded: ReadonlySet<string> = new Set();

const heights: Record<Row["kind"], number> = {
  epic: epicHeight,
  undated: epicHeight,
  issue: rowHeight,
  intro: introHeight,
};

/** A bar that is moved, resized or about to be set. */
interface Draft {
  id: string;
  mode: Mode | "set";
  span: Span;
  /** Where the bar was before. As soon as the issue has other dates, the draft is over. */
  base: Span | null;
  /** The pointer has let go, and the new dates are being saved. */
  dropped: boolean;
}

const same = (a: Span | null, b: Span | null) => a?.[0] === b?.[0] && a?.[1] === b?.[1];

interface TimelineViewProps {
  project: ProjectDetail;
  /** The epics with the work below them, see workByEpic. */
  groups: EpicWork[];
  /** With a filter, the IDs of what it found. */
  found: ReadonlySet<string> | null;
  sprints: Sprint[];
  releases: Release[];
  /** The bar at the top, with the time in view and the ways to another one. */
  toolbar: (lead: ReactNode) => ReactNode;
  /** Stands in place of the rows when there are none. */
  empty: ReactNode;
  /** The issues are on their way, and the sprints and releases. */
  waiting: boolean;
  plansWaiting: boolean;
  /** Planned issues have a row too, and are not only a number. */
  everyRow: boolean;
  finishedEpics: boolean;
  /** Shows all blocking links, not only those of the row under the pointer. */
  allLinks: boolean;
  onSave: (change: DateChange) => void;
  onEdit: (issue: Issue) => void;
}

export function TimelineView({
  project,
  groups,
  found,
  sprints,
  releases,
  toolbar,
  empty,
  waiting,
  plansWaiting,
  everyRow,
  finishedEpics,
  allLinks,
  onSave,
  onEdit,
}: TimelineViewProps) {
  const writable = canWriteProject(project);
  const weekStartsOn = useWeekStart();
  const today = dayNumber(useToday());
  const keysId = useId();
  const works = useMemo(() => groups.flatMap((group) => group.works), [groups]);

  // Rows

  const foldedIds = foldedStore.use();
  const undatedOpen = undatedStore.use();
  const [held, setHeld] = useState<HeldWork>(() => new Map());
  const options = useMemo(
    (): Omit<RowOptions, "folded"> => ({
      groups,
      otherId: `none-${project.id}`,
      held,
      undatedOpen,
      everyRow,
      finishedEpics,
      found,
    }),
    [groups, project.id, held, undatedOpen, everyRow, finishedEpics, found],
  );
  const rows = useMemo(
    () => timelineRows({ ...options, folded: new Set(foldedIds) }),
    [options, foldedIds],
  );
  const tops = useMemo(() => {
    let top = 0;
    return rows.map(({ kind }) => {
      const own = top;
      top += heights[kind];
      return own;
    });
  }, [rows]);
  const issueRows = useMemo(
    () =>
      new Map(
        rows.flatMap((row, index) => (row.kind === "issue" ? [[row.id, { row, index }]] : [])),
      ),
    [rows],
  );
  const user = useFindUser(project.workspace_id);
  const byId = useMemo(
    () => ({
      types: new Map(project.types.map((type) => [type.id, type])),
      statuses: new Map(project.statuses.map((status) => [status.id, status])),
    }),
    [project],
  );
  const statusOf = useCallback((issue: Issue) => byId.statuses.get(issue.status_id), [byId]);

  // Days

  const dayWidth = dayWidthStore.use();
  const zoom = zoomAt(dayWidth);
  const chosenNames = namesStore.use();
  const range = useMemo(() => rangeOf(today, daysOf(groups)), [today, groups]);
  const [from, to] = range;
  const time = useTimeView({
    // It is often the same one again, and then no day has moved.
    range: useMemo((): Span => [from, to], [from, to]),
    today,
    dayWidth,
    weekStartsOn,
    onDayWidth: dayWidthStore.set,
    names: (box) => namesWidth(chosenNames, box),
  });
  const { scroller, goTo, goToToday, names, scale } = time;
  const { placeOf, dayAt } = scale;
  const parts = { scale, weekStartsOn, ...ticks(zoom, time.days, weekStartsOn) };
  const now = placeAt(zoom, today, weekStartsOn);
  const step = (by: 1 | -1) => {
    const day = time.leftDay();
    const start = periodStart(Math.floor(day + 0.05), stepOf[zoom], weekStartsOn);
    // Back from the middle of a period goes to its own start first.
    const whole = day - start < 1;
    goTo(periodStart(start, stepOf[zoom], weekStartsOn, by > 0 ? 1 : whole ? -1 : 0));
  };
  const todayAt = placeOf(today + 0.5) - time.left;
  // Half a screen more on both sides, in steps, so that the numbers are not drawn with each pixel.
  const [firstDay, lastDay] = time.days;
  const stride = Math.max(7, Math.ceil((lastDay - firstDay) / 2));
  const nearFirst = (Math.floor(firstDay / stride) - 1) * stride;
  const nearLast = (Math.ceil(lastDay / stride) + 1) * stride;
  const near = useMemo((): Span => [nearFirst, nearLast], [nearFirst, nearLast]);

  const stuck = headHeight + (sprints.length + releases.length > 0 ? plansHeight : 0);
  const virtual = useVirtualizer({
    count: rows.length,
    getScrollElement: () => scroller.current,
    estimateSize: useCallback((index: number) => heights[rows[index]?.kind ?? "issue"], [rows]),
    getItemKey: useCallback((index: number) => rows[index]?.id ?? index, [rows]),
    scrollMargin: stuck,
    scrollPaddingStart: stuck,
    overscan: 8,
  });

  /** What gets the focus as soon as its row is on screen. */
  const wanted = useRef<{ id: string; part: string } | null>(null);
  const focusWanted = () => {
    const { current } = wanted;
    const line =
      current && scroller.current?.querySelector(`[data-id="${CSS.escape(current.id)}"]`);
    if (!line) return;
    wanted.current = null;
    const part =
      line.querySelector<HTMLElement>(`[data-part="${current.part}"]`) ??
      line.querySelector<HTMLElement>('[data-part="name"]');
    part?.focus();
  };
  // A row that was far away comes only after the list has scrolled to it.
  useLayoutEffect(focusWanted);
  const focusRow = (index: number, part: string) => {
    const row = rows[index];
    if (!row) return;
    virtual.scrollToIndex(index);
    wanted.current = { id: row.id, part };
    focusWanted();
  };

  /** The issue that a number above the names went to last, for each of them. */
  const visited = useRef<Partial<Record<OpenGroup, string>>>({});
  const [next, setNext] = useState<string | null>(null);
  const onNext = (group: OpenGroup) => {
    let epic = "";
    const all = timelineRows({ ...options, folded: noneFolded }).flatMap((row) => {
      if (row.kind === "epic") epic = row.id;
      return row.kind === "issue" && inSummary(row.work, group) ? [{ id: row.id, epic }] : [];
    });
    const last = all.findIndex(({ id }) => id === visited.current[group]);
    const found = all[(last + 1) % all.length];
    if (!found) return;
    visited.current[group] = found.id;
    foldedStore.set(foldedStore.get().filter((id) => id !== found.epic));
    setNext(found.id);
  };
  useEffect(() => {
    const at = next === null ? undefined : issueRows.get(next);
    if (!at) return;
    setNext(null);
    focusRow(at.index, "name");
  });

  // Changes

  const [draft, setDraft] = useState<Draft | null>(null);
  const [active, setActive] = useState<string | null>(null);
  const [pointed, setPointed] = useState<string | null>(null);
  if (draft && !same(issueRows.get(draft.id)?.row.span ?? null, draft.base)) setDraft(null);

  /** Before the dates of a row change, so that it stays where it is. */
  const hold = useCallback(({ issue, work }: IssueRow) => {
    setHeld((last) => (last.has(issue.id) ? last : new Map(last).set(issue.id, work)));
  }, []);

  const actions = useMemo<RowActions>(() => {
    const box = () => scroller.current as HTMLElement;
    const drop = (row: IssueRow, mode: Mode | "set", span: Span, change: DateChange) => {
      if (same(span, row.span)) return setDraft(null);
      setDraft({ id: row.id, mode, span, base: row.span, dropped: true });
      hold(row);
      onSave(change);
    };
    const set = (row: IssueRow, span: Span) =>
      drop(row, "set", span, { id: row.id, ...datesOf(span) });
    const suggested = (day: number): Span => [day, day + clickLength[zoom] - 1];
    return {
      fold: (id) => {
        const before = foldedStore.get();
        foldedStore.set(
          before.includes(id)
            ? before.filter((other) => other !== id)
            : [...before, id].slice(-mostFolded),
        );
      },
      edit: (issue, day) => {
        const text = day === undefined ? null : dayText(day);
        onEdit(text ? { ...issue, start_date: text, due_date: text } : issue);
      },
      hold,
      grab: (row, mode, event) => {
        const { span } = row;
        if (!span) return;
        const show = (days: number) =>
          setDraft({
            id: row.id,
            mode,
            span: shiftSpan(span, mode, days),
            base: span,
            dropped: false,
          });
        startDayDrag(event, {
          scroller: box(),
          names,
          dayAt,
          onMove: show,
          onDrop: (days) =>
            drop(row, mode, shiftSpan(span, mode, days), shifted(row.issue, mode, days)),
          onCancel: () => setDraft(null),
        });
      },
      aim: (row, day) =>
        setDraft((last) => {
          if (last?.dropped || (last && last.id !== row.id && day === null)) return last;
          if (day === null) return null;
          const span = suggested(day);
          if (last?.id === row.id && same(last.span, span)) return last;
          return { id: row.id, mode: "set", span, base: null, dropped: false };
        }),
      draw: (row, day, event) => {
        const drawn = (days: number): Span => [
          Math.min(day, day + days),
          Math.max(day, day + days),
        ];
        startDayDrag(event, {
          scroller: box(),
          names,
          dayAt,
          onMove: (days) =>
            setDraft({ id: row.id, mode: "set", span: drawn(days), base: null, dropped: false }),
          onDrop: (days) => set(row, drawn(days)),
          onCancel: () => setDraft(null),
        });
      },
      set: (row, day) => set(row, suggested(day)),
      goTo: (day) => goTo(day, 32),
    };
  }, [scroller, names, dayAt, zoom, goTo, hold, onSave, onEdit]);

  // Keys and pointer

  /** Moves the dates of an issue. True when the key was for that. */
  const moveDates = useCallback(
    (event: KeyboardEvent, issue: Issue): boolean => {
      const change = dateStep(event);
      if (!change) return false;
      event.preventDefault();
      if (issue.start_date || issue.due_date) onSave(shifted(issue, change.mode, change.by));
      return true;
    },
    [onSave],
  );

  /** Up and down go to the same place in the next row, left and right fold or go along the numbers. */
  const onKeyDown = (event: KeyboardEvent<HTMLElement>) => {
    const target = event.target as HTMLElement;
    const part = target.closest<HTMLElement>("[data-part]")?.dataset.part;
    const line = target.closest<HTMLElement>("[data-index]");
    const index = Number(line?.dataset.index);
    const row = rows[index];
    if (!part || !line || !row) return;
    const isNumber = part !== "name" && part !== "bar";
    const issue = row.kind === "issue" ? row.issue : row.kind === "epic" ? row.epic : null;
    if (writable && issue && !isNumber && dateStep(event)) {
      if (row.kind === "issue") hold(row);
      moveDates(event, issue);
      return;
    }
    if (event.shiftKey || event.altKey || event.ctrlKey || event.metaKey) return;

    const along = event.key === "ArrowLeft" ? -1 : event.key === "ArrowRight" ? 1 : 0;
    if (along && row.kind === "epic") {
      event.preventDefault();
      if (part === "name" && row.parent && row.open === along < 0) return actions.fold(row.id);
      const numbers = [...line.querySelectorAll<HTMLElement>("[data-part]")]
        .filter(({ dataset }) => dataset.part !== "name")
        .sort((a, b) => a.offsetLeft - b.offsetLeft);
      const at = isNumber ? numbers.indexOf(target) + along : along > 0 ? 0 : -1;
      const other =
        at < 0 && isNumber ? line.querySelector<HTMLElement>('[data-part="name"]') : numbers[at];
      other?.focus();
      return;
    }

    const by = event.key === "ArrowUp" ? -1 : event.key === "ArrowDown" ? 1 : 0;
    if (!by) return;
    event.preventDefault();
    let other = index + by;
    const fits = (at: Row) =>
      isNumber ? at.kind === "epic" : at.kind === "epic" || at.kind === "issue";
    while (rows[other] && !fits(rows[other] as Row)) other += by;
    focusRow(other, part);
  };
  const follow = (event: PointerEvent | FocusEvent) => {
    const target = event.target as HTMLElement;
    setActive(target.closest<HTMLElement>("[data-id]")?.dataset.id ?? null);
    const onBar = event.type === "pointerover" && target.closest('[data-part="bar"]') !== null;
    setPointed(onBar ? (target.closest<HTMLElement>("[data-id]")?.dataset.id ?? null) : null);
  };
  const leave = () => {
    setActive(null);
    setPointed(null);
  };

  // What is drawn

  // Without any epic in sight there is nothing to tell the rows apart from.
  const otherTitle = rows.some((row) => row.kind === "epic" && row.epic)
    ? t("planning.timeline.noEpic")
    : t("planning.timeline.all");
  const spanNow = (row: IssueRow) => (draft?.id === row.id ? draft.span : row.span);
  const place = (row: IssueRow) => barAt(scale, row, spanNow(row), [now.start, now.end]);
  const hiddenSide = (row: IssueRow, { left, right }: { left: number; right: number }) => {
    if (!row.bar || time.width === 0) return null;
    if (right <= time.left) return "left" as const;
    return left >= time.left + time.width ? ("right" as const) : null;
  };

  const { data: links } = useProjectLinks(project.workspace_id, project.id);
  const pairs = useMemo(() => blockingPairs(links, issueRows), [links, issueRows]);
  const lineActive = draft?.id ?? active;
  const items = virtual.getVirtualItems();
  const lines = pairs.flatMap((pair): BlockingLine[] => {
    const strong = pair.source_id === lineActive || pair.target_id === lineActive;
    if (!allLinks && !strong) return [];
    const source = issueRows.get(pair.source_id);
    const target = issueRows.get(pair.target_id);
    if (!source?.row.bar || !target?.row.bar) return [];
    const first = spanNow(source.row);
    const second = spanNow(target.row);
    const [upper, lower] = [source.index, target.index].sort((a, b) => a - b) as [number, number];
    if (lower < (items[0]?.index ?? 0) || upper > (items.at(-1)?.index ?? 0)) return [];
    const middle = ({ index }: { index: number }) => (tops[index] ?? 0) + rowHeight / 2;
    return [
      {
        id: pair.id,
        from: { x: place(source.row).right, y: middle(source) },
        to: { x: place(target.row).left, y: middle(target) },
        clash: first !== null && second !== null && second[0] <= first[1],
        strong,
      },
    ];
  });

  const bubbleId = draft && !draft.dropped ? draft.id : draft ? null : pointed;
  const bubbleRow = bubbleId ? issueRows.get(bubbleId) : undefined;
  // What stands in the place of the present shows no dates.
  const bubbleSpan = bubbleRow && bubbleRow.row.bar !== "now" ? spanNow(bubbleRow.row) : null;
  const summary = waiting ? <SummarySkeleton /> : <Summary works={works} onNext={onNext} />;
  const scrollTop = virtual.scrollOffset ?? 0;

  return (
    <>
      {toolbar(
        <TimelineHead
          view={time.days}
          zoom={zoom}
          onZoom={time.zoomTo}
          onStep={step}
          onToday={goToToday}
          todayInView={todayAt >= 0 && todayAt <= time.width}
        />,
      )}
      {writable && (
        <p id={keysId} hidden>
          {t("planning.dates.keys")}
        </p>
      )}
      {(waiting || works.length > 0) && <SummaryLine>{summary}</SummaryLine>}
      <div
        className="relative isolate flex min-h-0 flex-1 flex-col overflow-clip"
        style={{ "--names": `${names}px` } as CSSProperties}
      >
        <div
          ref={scroller}
          onScroll={time.onScroll}
          className="min-h-0 flex-1 scroll-pt-24 scroll-pr-4 overflow-auto overscroll-contain"
        >
          {/* The style for less motion gives all changes a short transition, but the width has to be
              there at once, because the place of the days is set right after it. */}
          <div
            className="flex min-h-full flex-col transition-none"
            style={{ width: names + scale.width }}
          >
            <ScaleHead {...parts} left={time.left} summary={summary}>
              {plansWaiting ? (
                <PlansSkeleton />
              ) : (
                <Plans sprints={sprints} releases={releases} scale={scale} />
              )}
            </ScaleHead>
            <div
              className="relative flex shrink-0 grow flex-col"
              style={{ minHeight: virtual.getTotalSize() + rowHeight }}
            >
              <ScaleLines {...parts} left={time.left} />
              {/* Above the ground of the epics and below the numbers. */}
              <div className="pointer-events-none absolute inset-y-0 right-0 left-(--names) z-[1] overflow-clip">
                <ReleaseLines releases={releases} scale={scale} />
              </div>
              {waiting ? (
                <TimelineRowsSkeleton
                  width={time.box}
                  left={time.left}
                  scale={scale}
                  weekStartsOn={weekStartsOn}
                />
              ) : rows.length === 0 ? (
                <div
                  className="sticky left-0 z-10 flex grow flex-col bg-background"
                  style={{ width: time.box }}
                >
                  {empty}
                </div>
              ) : (
                <>
                  <BlockingLines lines={lines} />
                  {/* Covers the bars that go out of view on the left. The names lie on it. */}
                  <div className="pointer-events-none absolute inset-0">
                    <div className="sticky left-0 z-[5] h-full w-(--names) border-r bg-background" />
                  </div>
                  <ul
                    aria-label={t("common.nav.timeline")}
                    onKeyDown={onKeyDown}
                    onPointerOver={follow}
                    onPointerLeave={leave}
                    onFocus={follow}
                    onBlur={leave}
                  >
                    {items.map((item) => {
                      const row = rows[item.index];
                      if (!row) return null;
                      const top = tops[item.index] ?? 0;
                      const line = { index: item.index, count: rows.length, top, writable, keysId };
                      if (row.kind === "epic") {
                        const title = row.epic?.title ?? otherTitle;
                        return (
                          <EpicLine
                            key={row.id}
                            {...line}
                            row={row}
                            title={title}
                            type={row.epic ? byId.types.get(row.epic.type_id) : undefined}
                            today={today}
                            actions={actions}
                          >
                            <Numbers
                              works={row.works}
                              title={title}
                              scale={scale}
                              weekStartsOn={weekStartsOn}
                              near={near}
                              status={statusOf}
                              onEdit={writable ? onEdit : undefined}
                              onKeyDown={writable ? moveDates : undefined}
                            />
                          </EpicLine>
                        );
                      }
                      if (row.kind !== "issue") {
                        return (
                          <li key={row.id} className="absolute inset-x-0" style={{ top }}>
                            <div className="sticky left-0 z-10" style={{ width: time.box }}>
                              {row.kind === "intro" ? (
                                <TimelineIntro height={introHeight} writable={writable} />
                              ) : (
                                <GroupHeader
                                  title={t("planning.timeline.undated")}
                                  // Its name stands below those of the epics.
                                  icon={<span className="w-4 shrink-0 @max-xl:hidden" />}
                                  open={row.open}
                                  onToggle={() => undatedStore.set(!row.open)}
                                  facts={
                                    <>
                                      <span>{row.count}</span>
                                      {writable && row.open && (
                                        <span className="@max-2xl:hidden pointer-coarse:hidden">
                                          {t("planning.timeline.hint")}
                                        </span>
                                      )}
                                    </>
                                  }
                                  className={cn(headingGround, "pointer-coarse:h-11")}
                                />
                              )}
                            </div>
                          </li>
                        );
                      }
                      const mine = draft?.id === row.id;
                      const at = place(row);
                      return (
                        <IssueLine
                          key={row.id}
                          {...line}
                          row={row}
                          person={user(row.issue.assignee_id)}
                          status={statusOf(row.issue)}
                          {...at}
                          span={spanNow(row)}
                          dragged={mine && draft.mode !== "set" && !draft.dropped}
                          suggested={mine && draft.mode === "set" && !draft.dropped}
                          scale={scale}
                          hidden={hiddenSide(row, at)}
                          cut={at.left < time.left && at.right - time.left < textRoom}
                          actions={actions}
                        />
                      );
                    })}
                  </ul>
                  {bubbleRow && bubbleSpan && (
                    <DateBubble
                      key={draft ? "draft" : bubbleRow.row.id}
                      span={bubbleSpan}
                      today={today}
                      end={draft?.mode === "start" || draft?.mode === "end" ? draft.mode : null}
                      waits={!draft}
                      {...place(bubbleRow.row)}
                      view={[time.left, time.left + time.width]}
                      top={tops[bubbleRow.index] ?? 0}
                      below={(tops[bubbleRow.index] ?? 0) - scrollTop < 24}
                    />
                  )}
                </>
              )}
            </div>
          </div>
        </div>
        <NamesEdge width={names} />
      </div>
    </>
  );
}
