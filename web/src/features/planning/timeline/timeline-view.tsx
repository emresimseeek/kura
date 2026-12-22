import { useVirtualizer } from "@tanstack/react-virtual";
import {
  type CSSProperties,
  type FocusEvent,
  type KeyboardEvent,
  type PointerEvent,
  type ReactNode,
  useId,
  useMemo,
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
import type { DateChange } from "../dates-dialog";
import { type Mode, shifted } from "../timeline-model";
import { type BlockingLine, BlockingLines } from "./blocking-lines";
import { DateBubble } from "./date-bubble";
import { startDayDrag } from "./day-drag";
import { TimelineHead } from "./head";
import { TimelineIntro } from "./intro";
import {
  headHeight,
  heightOf,
  introHeight,
  namesStore,
  namesWidth,
  narrowestBar,
  plansHeight,
  rowHeight,
  topOf,
} from "./layout";
import { NamesEdge } from "./names-edge";
import { Plans, ReleaseLines } from "./plans";
import { type RowActions, TimelineRow } from "./row";
import { blockingPairs, type IssueRow, type SeenSpans, shiftSpan, timelineRows } from "./rows";
import {
  clickLength,
  dayNumber,
  dayText,
  dayWidthStore,
  periodStart,
  rangeOf,
  type Span,
  stepOf,
  ticks,
  zoomAt,
} from "./scale";
import { ScaleHead, ScaleLines } from "./scale-head";
import { PlansSkeleton, TimelineRowsSkeleton } from "./skeleton";
import { useTimeView } from "./use-time-view";

const foldedStore = persisted<string[]>("timeline-folded", []);
const undatedOpen = persisted("timeline-undated", true);
/** So many folded issues are remembered, the latest ones. */
const mostFolded = 500;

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
  issues: Issue[];
  sprints: Sprint[];
  releases: Release[];
  /** The bar at the top, with the time in view and the ways to another one. */
  toolbar: (lead: ReactNode) => ReactNode;
  /** Stands in place of the rows when there are none. */
  empty: ReactNode;
  /** The issues are on their way, and the sprints and releases. */
  waiting: boolean;
  plansWaiting: boolean;
  /** Shows all blocking links, not only those of the row under the pointer. */
  allLinks: boolean;
  onSave: (change: DateChange) => void;
  onEdit: (issue: Issue) => void;
}

export function TimelineView({
  project,
  issues,
  sprints,
  releases,
  toolbar,
  empty,
  waiting,
  plansWaiting,
  allLinks,
  onSave,
  onEdit,
}: TimelineViewProps) {
  const writable = canWriteProject(project);
  const weekStartsOn = useWeekStart();
  const today = dayNumber(useToday());
  const keysId = useId();

  // Rows

  const foldedIds = foldedStore.use();
  const folded = useMemo(() => new Set(foldedIds), [foldedIds]);
  const undated = undatedOpen.use();
  const [seen] = useState<SeenSpans>(() => new Map());
  const rows = useMemo(
    () => timelineRows(issues, seen, folded, undated),
    [issues, seen, folded, undated],
  );
  const issueRows = useMemo(
    () =>
      new Map(
        rows.flatMap((row, index) => (row.kind === "issue" ? [[row.id, { row, index }]] : [])),
      ),
    [rows],
  );
  const user = useFindUser(project.workspace_id);
  const nested = rows.some((row) => row.kind === "issue" && row.parent);
  const keyLength = useMemo(
    () => issues.reduce((longest, { key }) => Math.max(longest, key.length), 0),
    [issues],
  );
  const byId = useMemo(
    () => ({
      types: new Map(project.types.map((type) => [type.id, type])),
      statuses: new Map(project.statuses.map((status) => [status.id, status])),
    }),
    [project],
  );

  // Days

  const dayWidth = dayWidthStore.use();
  const zoom = zoomAt(dayWidth);
  const chosenNames = namesStore.use();
  const range = useMemo(
    () =>
      rangeOf(
        today,
        [...issueRows.values()].flatMap(({ row }) => (row.span ? [row.span] : [])),
      ),
    [today, issueRows],
  );
  const [from, to] = range;
  const time = useTimeView({
    range,
    today,
    dayWidth,
    onDayWidth: dayWidthStore.set,
    names: (box) => namesWidth(chosenNames, box),
  });
  const { scroller, goTo, names } = time;
  const scale = {
    zoom,
    from,
    dayWidth,
    today,
    ...ticks(zoom, time.days, weekStartsOn),
  };
  const step = (by: 1 | -1) => {
    const day = time.leftDay();
    const start = periodStart(Math.floor(day + 0.05), stepOf[zoom], weekStartsOn);
    // Back from the middle of a period goes to its own start first.
    const whole = day - start < 1;
    goTo(periodStart(start, stepOf[zoom], weekStartsOn, by > 0 ? 1 : whole ? -1 : 0));
  };
  const todayAt = (today + 0.5 - from) * dayWidth - time.left;

  const stuck = headHeight + (sprints.length + releases.length > 0 ? plansHeight : 0);
  const virtual = useVirtualizer({
    count: rows.length,
    getScrollElement: () => scroller.current,
    estimateSize: (index) => {
      const row = rows[index];
      return row ? heightOf(row) : rowHeight;
    },
    getItemKey: (index) => rows[index]?.id ?? index,
    scrollMargin: stuck,
    scrollPaddingStart: stuck,
    overscan: 8,
  });

  // Changes

  const [draft, setDraft] = useState<Draft | null>(null);
  const [active, setActive] = useState<string | null>(null);
  const [pointed, setPointed] = useState<string | null>(null);
  if (draft && !same(issueRows.get(draft.id)?.row.span ?? null, draft.base)) setDraft(null);

  const actions = useMemo<RowActions>(() => {
    const box = () => scroller.current as HTMLElement;
    const drop = (row: IssueRow, mode: Mode | "set", span: Span, change: DateChange) => {
      if (same(span, row.span)) return setDraft(null);
      setDraft({ id: row.id, mode, span, base: row.span, dropped: true });
      onSave(change);
    };
    const set = (row: IssueRow, span: Span) =>
      drop(row, "set", span, {
        id: row.id,
        start_date: dayText(span[0]),
        due_date: dayText(span[1]),
      });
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
      edit: ({ issue }, day) => {
        const text = day === undefined ? null : dayText(day);
        onEdit(text ? { ...issue, start_date: text, due_date: text } : issue);
      },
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
          dayWidth,
          onMove: show,
          onDrop: (days) =>
            drop(row, mode, shiftSpan(span, mode, days), shifted(row.issue, mode, days)),
          onCancel: () => setDraft(null),
        });
      },
      shift: (row, mode, by) => {
        onSave(shifted(row.issue, mode, by));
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
          dayWidth,
          onMove: (days) =>
            setDraft({ id: row.id, mode: "set", span: drawn(days), base: null, dropped: false }),
          onDrop: (days) => set(row, drawn(days)),
          onCancel: () => setDraft(null),
        });
      },
      set: (row, day) => set(row, suggested(day)),
      goTo: (day) => goTo(day, 32),
    };
  }, [scroller, names, dayWidth, zoom, goTo, onSave, onEdit]);

  // Keys and pointer

  /** Up and down go to the same place in the next row. */
  const onKeyDown = (event: KeyboardEvent<HTMLElement>) => {
    const target = event.target as HTMLElement;
    const part = target.closest<HTMLElement>("[data-part]")?.dataset.part;
    const index = Number(target.closest<HTMLElement>("[data-index]")?.dataset.index);
    if (!part || event.shiftKey || event.altKey || event.ctrlKey || event.metaKey) return;
    const row = rows[index];
    if (part === "name" && row?.kind === "issue" && row.parent) {
      if (event.key === (row.open ? "ArrowLeft" : "ArrowRight")) {
        event.preventDefault();
        actions.fold(row.id);
        return;
      }
    }
    const by = event.key === "ArrowUp" ? -1 : event.key === "ArrowDown" ? 1 : 0;
    if (!by) return;
    event.preventDefault();
    let next = index + by;
    while (rows[next] && rows[next]?.kind !== "issue") next += by;
    if (!rows[next]) return;
    virtual.scrollToIndex(next);
    requestAnimationFrame(() => {
      const line = scroller.current?.querySelector(`[data-index="${next}"]`);
      const found =
        line?.querySelector<HTMLElement>(`[data-part="${part}"]`) ??
        line?.querySelector<HTMLElement>('[data-part="name"]');
      found?.focus();
    });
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

  const spanNow = (row: IssueRow) => (draft?.id === row.id ? draft.span : row.span);
  const place = (span: Span) => {
    const left = (span[0] - from) * dayWidth;
    return { left, right: left + Math.max((span[1] - span[0] + 1) * dayWidth, narrowestBar) };
  };
  const hiddenSide = (span: Span | null) => {
    if (!span || time.width === 0) return null;
    const { left, right } = place(span);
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
    const first = source && spanNow(source.row);
    const second = target && spanNow(target.row);
    if (!first || !second) return [];
    const [upper, lower] = [source.index, target.index].sort((a, b) => a - b) as [number, number];
    if (lower < (items[0]?.index ?? 0) || upper > (items.at(-1)?.index ?? 0)) return [];
    const middle = ({ index }: { index: number }) => topOf(rows, index) + rowHeight / 2;
    return [
      {
        id: pair.id,
        from: { x: place(first).right, y: middle(source) },
        to: { x: place(second).left, y: middle(target) },
        clash: source.row.issue.resolved_at === null && second[0] <= first[1],
        strong,
      },
    ];
  });

  const bubbleId = draft && !draft.dropped ? draft.id : draft ? null : pointed;
  const bubbleRow = bubbleId ? issueRows.get(bubbleId) : undefined;
  const bubbleSpan = bubbleRow && spanNow(bubbleRow.row);
  const scrollTop = virtual.scrollOffset ?? 0;

  return (
    <>
      {toolbar(
        <TimelineHead
          view={time.days}
          zoom={zoom}
          onZoom={time.zoomTo}
          onStep={step}
          onToday={time.goToToday}
          todayInView={todayAt >= 0 && todayAt <= time.width}
        />,
      )}
      {writable && (
        <p id={keysId} hidden>
          {t("planning.dates.keys")}
        </p>
      )}
      <div
        className="relative isolate flex min-h-0 flex-1 flex-col overflow-clip"
        style={{ "--names": `${names}px`, "--key": keyLength } as CSSProperties}
      >
        <div
          ref={scroller}
          onScroll={time.onScroll}
          className="min-h-0 flex-1 scroll-pt-20 scroll-pr-4 overflow-auto overscroll-contain"
        >
          {/* The style for less motion gives all changes a short transition, but the width has to be
              there at once, because the place of the days is set right after it. */}
          <div
            className="flex min-h-full flex-col transition-none"
            style={{ width: names + (to - from + 1) * dayWidth }}
          >
            <ScaleHead {...scale} left={time.left} issues={issues.length}>
              {plansWaiting ? (
                <PlansSkeleton />
              ) : (
                <Plans sprints={sprints} releases={releases} from={from} dayWidth={dayWidth} />
              )}
            </ScaleHead>
            <div
              className="relative flex shrink-0 grow flex-col"
              style={{ minHeight: virtual.getTotalSize() + rowHeight }}
            >
              <ScaleLines {...scale} />
              <div className="pointer-events-none absolute inset-y-0 right-0 left-(--names) overflow-clip">
                <ReleaseLines releases={releases} from={from} dayWidth={dayWidth} />
              </div>
              {waiting ? (
                <TimelineRowsSkeleton width={time.box} />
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
                      const top = topOf(rows, item.index);
                      if (row.kind !== "issue") {
                        return (
                          <li key={row.id} className="absolute inset-x-0" style={{ top }}>
                            <div className="sticky left-0 z-10" style={{ width: time.box }}>
                              {row.kind === "intro" ? (
                                <TimelineIntro height={introHeight} writable={writable} />
                              ) : (
                                <GroupHeader
                                  title={t("planning.timeline.undated")}
                                  open={row.open}
                                  onToggle={() => undatedOpen.set(!row.open)}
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
                                  className="h-8"
                                />
                              )}
                            </div>
                          </li>
                        );
                      }
                      const span = spanNow(row);
                      const mine = draft?.id === row.id;
                      return (
                        <TimelineRow
                          key={row.id}
                          row={row}
                          index={item.index}
                          count={rows.length}
                          top={top}
                          nested={nested}
                          type={byId.types.get(row.issue.type_id)}
                          person={user(row.issue.assignee_id)}
                          status={byId.statuses.get(row.issue.status_id)}
                          span={span}
                          dragged={mine && draft.mode !== "set" && !draft.dropped}
                          suggested={mine && draft.mode === "set" && !draft.dropped}
                          from={from}
                          dayWidth={dayWidth}
                          today={today}
                          hidden={hiddenSide(span)}
                          writable={writable}
                          keysId={keysId}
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
                      {...place(bubbleSpan)}
                      view={[time.left, time.left + time.width]}
                      top={topOf(rows, bubbleRow.index)}
                      below={topOf(rows, bubbleRow.index) - scrollTop < 24}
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
