import {
  type Active,
  type Announcements,
  DndContext,
  type DragEndEvent,
  type DragMoveEvent,
  DragOverlay,
  type DragStartEvent,
  KeyboardCode,
  type KeyboardCoordinateGetter,
  KeyboardSensor,
  type KeyboardSensorOptions,
  MouseSensor,
  TouchSensor,
  useDndContext,
  useDraggable,
  useSensor,
  useSensors,
} from "@dnd-kit/core";
import { defaultRangeExtractor, useVirtualizer } from "@tanstack/react-virtual";
import {
  createContext,
  type ReactNode,
  type Ref,
  type SyntheticEvent,
  use,
  useEffect,
  useEffectEvent,
  useImperativeHandle,
  useLayoutEffect,
  useMemo,
  useRef,
  useState,
} from "react";
import { createPortal } from "react-dom";
import type { Issue } from "@/api/types";
import { useShortcut } from "@/hooks/use-shortcut";
import { t } from "@/i18n";
import { cn } from "@/lib/utils";
import { followIssue } from "./actions/current";
import { holdTolerance } from "./actions/item-menu";
import { focusedIssue, type Selection } from "./selection";

/** What a cell can tell about itself, including the issues it does not render. */
interface Cell {
  row: number;
  column: number;
  items: Issue[];
  box: () => DOMRect | undefined;
  /** The place between issues at a height in the window: 0 is before the first one. */
  slotAt: (y: number) => number;
  /** A height in the window that leads to a place. */
  heightOf: (slot: number) => number;
  scrollTo: (index: number) => void;
}

interface Target {
  cell: string;
  slot: number;
}

interface Area {
  scroller: HTMLElement | null;
  /** Changes whenever a cell changes its size, because that moves the cells below it. */
  layout: number;
  observer: ResizeObserver;
  cells: Map<string, Cell>;
  target: Target | null;
  active: string | null;
  allowed: (cell: string) => boolean;
  ordered: boolean;
}

const AreaContext = createContext<Area | null>(null);
const MovingContext = createContext<ReadonlySet<string>>(new Set());

export interface DragAreaHandle {
  /** Scrolls until the issue is rendered. */
  reveal: (id: string) => void;
}

interface DragAreaProps {
  ref: Ref<DragAreaHandle>;
  /** Dragging a selected issue takes the whole selection along. */
  selection: Selection;
  /** Cells that refuse these issues are no drop targets. */
  canDrop: (cell: string, issues: Issue[]) => boolean;
  /** Off when the issues are sorted by a value: then only the cell counts, not the place in it. */
  ordered?: boolean;
  /** after is the issue to follow, or null for the front. It means nothing without an order. */
  onDrop: (cell: string, issues: Issue[], after: Issue | null) => void;
  /** Names a cell for screen readers. */
  cellName: (cell: string) => string;
  /** What follows the pointer. */
  renderOverlay: (issue: Issue) => ReactNode;
  className?: string;
  children: ReactNode;
}

/** Keys that mean something while an issue is moved with the keyboard. */
const dragKeys = new Set<string>([
  KeyboardCode.Up,
  KeyboardCode.Down,
  KeyboardCode.Left,
  KeyboardCode.Right,
  KeyboardCode.Space,
  KeyboardCode.Enter,
  KeyboardCode.Esc,
]);

// The same objects in every render. With new ones every card and row would render again.
const mouseOptions = { activationConstraint: { distance: 6 } };
const touchOptions = { activationConstraint: { delay: 250, tolerance: 8 } };
const keyboardOptions: KeyboardSensorOptions = {
  scrollBehavior: "auto",
  // Enter opens the issue.
  keyboardCodes: {
    start: [KeyboardCode.Space],
    cancel: [KeyboardCode.Esc],
    end: [KeyboardCode.Space, KeyboardCode.Enter],
  },
};

/**
 * Lets the keys of a drag through one after the other. Picking an issue up and each move take a
 * moment until everything is measured again, and a key pressed in between would be lost.
 */
function queueKeys() {
  const waiting: KeyboardEvent[] = [];
  // Nothing passes before ready is called, because the drag cannot answer yet.
  let busy = true;
  let sent: KeyboardEvent | undefined;
  let frame = 0;
  let timer: ReturnType<typeof setTimeout> | undefined;

  const next = () => {
    const event = waiting.shift();
    if (!event) {
      busy = false;
      return;
    }
    sent = new KeyboardEvent("keydown", {
      key: event.key,
      code: event.code,
      bubbles: true,
      cancelable: true,
    });
    settle();
    (event.target ?? document).dispatchEvent(sent);
  };
  /** A move is drawn in the first frame and measured, also after scrolling, by the second. */
  const settle = () => {
    busy = true;
    frame = requestAnimationFrame(() => {
      frame = requestAnimationFrame(next);
    });
  };
  const onKeyDown = (event: KeyboardEvent) => {
    if (event === sent || !dragKeys.has(event.code)) return;
    if (!busy) return settle();
    event.preventDefault();
    event.stopImmediatePropagation();
    waiting.push(event);
  };

  window.addEventListener("keydown", onKeyDown, { capture: true });
  return {
    // The keyboard sensor starts to listen in a timer of its own, which comes before this one.
    ready: () => {
      timer = setTimeout(settle);
    },
    stop: () => {
      window.removeEventListener("keydown", onKeyDown, { capture: true });
      clearTimeout(timer);
      cancelAnimationFrame(frame);
      waiting.length = 0;
    },
  };
}

/** Tells when the picked up issue is measured, so that keys can move it. */
function WhenMeasured({ run }: { run: () => void }) {
  const measured = useDndContext().activeNodeRect !== null;
  const ready = useEffectEvent(run);
  useEffect(() => {
    if (measured) ready();
  }, [measured]);
  return null;
}

const issueOf = (active: Active) => active.data.current?.issue as Issue | undefined;

function contains(box: DOMRect | undefined, x: number, y: number): boolean {
  return box !== undefined && x >= box.left && x <= box.right && y >= box.top && y <= box.bottom;
}

/**
 * The scrolling part of the board and the backlog. The place to drop is worked out from the
 * measured positions of all issues, so it is exact even next to issues that are not rendered.
 */
export function DragArea({
  ref,
  selection,
  canDrop,
  ordered = true,
  onDrop,
  cellName,
  renderOverlay,
  className,
  children,
}: DragAreaProps) {
  const [scroller, setScroller] = useState<HTMLElement | null>(null);
  const [layout, setLayout] = useState(0);
  const [cells] = useState(() => new Map<string, Cell>());
  const [observer] = useState(
    () =>
      new ResizeObserver(() => {
        // Side by side no cell moves another, and measured cards change the size while scrolling.
        const isBelow = (cell: Cell) => cell.row > 0;
        if ([...cells.values()].some(isBelow)) setLayout((value) => value + 1);
      }),
  );
  const [active, setActive] = useState<Issue | null>(null);
  const [moving, setMoving] = useState<Issue[]>([]);
  const [target, setTarget] = useState<Target | null>(null);
  // Drag events and announcements arrive before the next render, so they read the target here.
  const latest = useRef<Target | null>(null);
  // The keyboard asks the functions of the render in which the drag began.
  const taken = useRef<Issue[]>([]);
  const keys = useRef<ReturnType<typeof queueKeys> | null>(null);

  useEffect(() => () => observer.disconnect(), [observer]);
  useEffect(() => () => keys.current?.stop(), []);

  useImperativeHandle(ref, () => ({
    reveal: (id) => {
      for (const cell of cells.values()) {
        const index = cell.items.findIndex((issue) => issue.id === id);
        if (index >= 0) cell.scrollTo(index);
      }
    },
  }));

  const aim = (next: Target | null) => {
    if (latest.current?.cell === next?.cell && latest.current?.slot === next?.slot) return;
    latest.current = next;
    setTarget(next);
  };

  const start = (event: DragStartEvent) => {
    const issue = issueOf(event.active);
    if (!issue) return;
    taken.current = selection.has(issue.id) ? selection.issues : [issue];
    setActive(issue);
    setMoving(taken.current);
    if (event.activatorEvent instanceof KeyboardEvent) keys.current = queueKeys();
    for (const [id, cell] of cells) {
      const slot = cell.items.findIndex((item) => item.id === issue.id);
      if (slot >= 0) aim({ cell: id, slot });
    }
  };

  const follow = (event: DragMoveEvent) => {
    const rect = event.active.rect.current.translated;
    if (!rect) return;
    const x = rect.left + rect.width / 2;
    const y = rect.top + rect.height / 2;
    const found = [...cells].find(([, cell]) => contains(cell.box(), x, y));
    const slot = ordered ? found?.[1].slotAt(y) : 0;
    aim(found && canDrop(found[0], moving) ? { cell: found[0], slot: slot ?? 0 } : null);
  };

  const stop = () => {
    keys.current?.stop();
    keys.current = null;
    setActive(null);
    setMoving([]);
    aim(null);
  };

  const drop = ({ delta }: DragEndEvent) => {
    // Letting go without a move opens the menu of the issue on touch screens.
    const still = Math.hypot(delta.x, delta.y) <= holdTolerance;
    const place = still ? null : latest.current;
    const cell = place && cells.get(place.cell);
    if (place && cell) {
      const ids = new Set(moving.map((issue) => issue.id));
      const after = cell.items.slice(0, place.slot).findLast((issue) => !ids.has(issue.id));
      const from = cell.items.findIndex((issue) => ids.has(issue.id));
      const unmoved = moving.length === 1 && from >= 0 && cell.items[from - 1] === after;
      if (!ordered || !unmoved) onDrop(place.cell, moving, after ?? null);
    }
    stop();
  };

  /** The next cell to the side, above or below that takes the issues. */
  const nextCell = (from: Cell, horizontal: boolean, step: number, issues: Issue[]) => {
    const ahead = (cell: Cell) =>
      step * (horizontal ? cell.column - from.column : cell.row - from.row);
    return [...cells]
      .filter(([name, cell]) => {
        const inLine = horizontal ? cell.row === from.row : cell.column === from.column;
        return inLine && ahead(cell) > 0 && canDrop(name, issues);
      })
      .sort(([, a], [, b]) => ahead(a) - ahead(b))[0];
  };

  /** Up and down go from place to place, left and right to the next cell that takes the issue. */
  const coordinates: KeyboardCoordinateGetter = (event, { active: id, context }) => {
    const rect = context.collisionRect;
    const place = latest.current;
    const cell = place && cells.get(place.cell);
    if (!rect || !place || !cell) return;
    const vertical = event.code === KeyboardCode.Up || event.code === KeyboardCode.Down;
    const horizontal = event.code === KeyboardCode.Left || event.code === KeyboardCode.Right;
    if (!vertical && !horizontal) return;
    event.preventDefault();
    const step = event.code === KeyboardCode.Up || event.code === KeyboardCode.Left ? -1 : 1;

    let next = cell;
    let slot = place.slot;
    if (vertical && ordered) {
      slot += step;
      // The places directly before and after the issue itself are the same.
      if (cell.items[slot - 1]?.id === id) slot += step;
    }
    if (horizontal || !ordered || slot < 0 || slot > cell.items.length) {
      const found = nextCell(cell, horizontal, step, taken.current)?.[1];
      if (!found) return;
      next = found;
      if (!ordered) slot = 0;
      else if (vertical) slot = step > 0 ? 0 : found.items.length;
      else slot = Math.min(slot, found.items.length);
    }
    const box = next.box();
    if (!box) return;
    return {
      x: box.left + (box.width - rect.width) / 2,
      y: next.heightOf(slot) - rect.height / 2,
    };
  };

  const [announcement, setAnnouncement] = useState("");
  /** Moves the issue with the focus, or the whole selection, by one place or to the next cell. */
  const moveBy = (horizontal: boolean, step: number) => {
    const id = focusedIssue();
    const from = [...cells].find(([, cell]) => cell.items.some((issue) => issue.id === id));
    const issue = from?.[1].items.find((item) => item.id === id);
    if (!from || !issue) return;
    const issues = selection.has(issue.id) ? selection.issues : [issue];
    const ids = new Set(issues.map((item) => item.id));
    const others = (cell: Cell) => cell.items.filter((item) => !ids.has(item.id));

    let [name, cell] = from;
    const first = cell.items.findIndex((item) => ids.has(item.id));
    let slot = horizontal ? first : first + step;
    if (horizontal || !ordered || slot < 0 || slot > others(cell).length) {
      const next = nextCell(cell, horizontal, step, issues);
      if (next) {
        [name, cell] = next;
        if (!horizontal) slot = step > 0 ? 0 : others(cell).length;
      } else if (ordered || horizontal) {
        setAnnouncement(t("issues.drag.stuck", { key: issue.key }));
        return;
      }
    }
    // Without an order the screen says why an issue keeps its place.
    const stays = name === from[0];
    const chosen = stays && !ordered ? issues.filter((item) => cell.items.includes(item)) : issues;
    if (!canDrop(name, chosen)) {
      setAnnouncement(t("issues.drag.stuck", { key: issue.key }));
      return;
    }
    const rest = others(cell);
    slot = Math.min(slot, rest.length);
    followIssue(issue.id);
    onDrop(name, chosen, rest[slot - 1] ?? null);
    const values = { key: issue.key, place: cellName(name) };
    if (ordered) setAnnouncement(t("issues.drag.moved", { ...values, position: slot + 1 }));
    else setAnnouncement(stays ? "" : t("issues.drag.movedTo", values));
  };
  const movable = {
    enabled: active === null,
    // Elsewhere these keys select text.
    when: () => focusedIssue() !== undefined,
  };
  useShortcut("moveUp", () => moveBy(false, -1), movable);
  useShortcut("moveDown", () => moveBy(false, 1), movable);
  useShortcut("moveLeft", () => moveBy(true, -1), movable);
  useShortcut("moveRight", () => moveBy(true, 1), movable);

  const latestCoordinates = useRef(coordinates);
  useLayoutEffect(() => {
    latestCoordinates.current = coordinates;
  });
  const [keyboard] = useState(() => ({
    ...keyboardOptions,
    coordinateGetter: (...given: Parameters<KeyboardCoordinateGetter>) =>
      latestCoordinates.current(...given),
  }));
  const sensors = useSensors(
    useSensor(MouseSensor, mouseOptions),
    useSensor(TouchSensor, touchOptions),
    useSensor(KeyboardSensor, keyboard),
  );

  const describePlace = (key: string) => {
    const place = latest.current;
    const cell = place && cells.get(place.cell);
    if (!place || !cell) return t("issues.drag.nowhere", { key });
    if (!ordered) return t("issues.drag.overPlace", { key, place: cellName(place.cell) });
    return t("issues.drag.over", { key, place: cellName(place.cell), position: place.slot + 1 });
  };
  const announcements: Announcements = {
    onDragStart: (event) => t("issues.drag.started", { key: issueOf(event.active)?.key ?? "" }),
    onDragMove: (event) => describePlace(issueOf(event.active)?.key ?? ""),
    onDragOver: () => undefined,
    onDragEnd: (event) => t("issues.drag.dropped", { key: issueOf(event.active)?.key ?? "" }),
    onDragCancel: (event) => t("issues.drag.cancelled", { key: issueOf(event.active)?.key ?? "" }),
  };

  const activeId = active?.id ?? null;
  const area: Area = {
    scroller,
    layout,
    observer,
    cells,
    target,
    active: activeId,
    allowed: (cell) => activeId === null || canDrop(cell, moving),
    ordered,
  };
  const movingIds = useMemo(() => new Set(moving.map((issue) => issue.id)), [moving]);

  return (
    <DndContext
      sensors={sensors}
      accessibility={{
        announcements,
        screenReaderInstructions: { draggable: t("issues.drag.instructions") },
      }}
      onDragStart={start}
      onDragMove={follow}
      onDragEnd={drop}
      onDragCancel={stop}
    >
      <WhenMeasured run={() => keys.current?.ready()} />
      <AreaContext value={area}>
        <MovingContext value={movingIds}>
          <div
            ref={setScroller}
            className={cn("relative min-h-0 flex-1 overflow-auto overscroll-contain", className)}
          >
            {children}
          </div>
        </MovingContext>
      </AreaContext>
      <p role="status" className="sr-only">
        {announcement}
      </p>
      {/* In the body, because the content area is a container and would move what is fixed. */}
      {createPortal(
        <DragOverlay dropAnimation={null}>
          {active && (
            <div className="relative cursor-grabbing">
              {renderOverlay(active)}
              {moving.length > 1 && (
                <span className="absolute -top-2 -right-2 rounded-md bg-primary px-1.5 text-primary-foreground text-xs tabular-nums">
                  {moving.length}
                </span>
              )}
            </div>
          )}
        </DragOverlay>,
        document.body,
      )}
    </DndContext>
  );
}

function useArea(): Area {
  const area = use(AreaContext);
  if (!area) throw new Error("IssueCell needs a DragArea around it");
  return area;
}

/** Whether an issue is being dragged, and whether this cell takes it. */
export function useDropState(cell: string): { dragging: boolean; allowed: boolean } {
  const area = useArea();
  return { dragging: area.active !== null, allowed: area.allowed(cell) };
}

interface IssueCellProps {
  id: string;
  /** Where the arrow keys find the cell while dragging. */
  row: number;
  column: number;
  items: Issue[];
  /** The usual height of one issue. The real one is measured. */
  estimate: number;
  gap?: number;
  render: (issue: Issue) => ReactNode;
  label: string;
  className?: string;
}

/** A list of issues that takes dropped ones and renders only what is visible. */
export function IssueCell({
  id,
  row,
  column,
  items,
  estimate,
  gap = 0,
  render,
  label,
  className,
}: IssueCellProps) {
  const area = useArea();
  const { cells, observer, scroller } = area;
  const boxRef = useRef<HTMLDivElement>(null);
  const listRef = useRef<HTMLUListElement>(null);
  const [margin, setMargin] = useState(0);
  const activeIndex = area.active ? items.findIndex((issue) => issue.id === area.active) : -1;

  const virtualizer = useVirtualizer({
    count: items.length,
    getScrollElement: () => scroller,
    estimateSize: () => estimate,
    getItemKey: (index) => items[index]?.id ?? index,
    gap,
    overscan: 6,
    scrollMargin: margin,
    useFlushSync: false,
    rangeExtractor: (range) => {
      const visible = defaultRangeExtractor(range);
      // The dragged issue must stay in the page, or the drag would end.
      if (activeIndex < 0 || visible.includes(activeIndex)) return visible;
      return [...visible, activeIndex].sort((a, b) => a - b);
    },
  });

  // Not after scrolling, which moves nothing in the area and renders this many times a second.
  // biome-ignore lint/correctness/useExhaustiveDependencies: another area or list moves the cell
  useLayoutEffect(() => {
    const list = listRef.current;
    if (!list || !scroller) return;
    const top = list.getBoundingClientRect().top - scroller.getBoundingClientRect().top;
    setMargin(Math.round(top + scroller.scrollTop));
  }, [scroller, area, items]);

  useLayoutEffect(() => {
    const places = virtualizer.measurementsCache;
    const top = () => listRef.current?.getBoundingClientRect().top ?? 0;
    cells.set(id, {
      row,
      column,
      items,
      box: () => boxRef.current?.getBoundingClientRect(),
      slotAt: (y) => {
        const offset = y - top() + margin;
        const slot = places.findIndex((place) => offset < (place.start + place.end) / 2);
        return slot < 0 ? items.length : slot;
      },
      heightOf: (slot) => {
        const place = places[slot];
        const last = places.at(-1);
        return top() + 1 + (place ? place.start - margin : last ? last.end - margin : 0);
      },
      scrollTo: (index) => virtualizer.scrollToIndex(index, { align: "center" }),
    });
  });

  useEffect(() => () => void cells.delete(id), [cells, id]);

  useEffect(() => {
    const box = boxRef.current;
    if (!box) return;
    observer.observe(box);
    return () => observer.unobserve(box);
  }, [observer]);

  const over = area.target?.cell === id;
  const slot = over && area.ordered ? (area.target?.slot ?? null) : null;
  const end = virtualizer.getTotalSize();
  const before = slot === null ? undefined : virtualizer.measurementsCache[slot];

  return (
    <div
      ref={boxRef}
      // Without an order the whole cell is the target, unless the issue is in it already.
      data-over={(over && !area.ordered && activeIndex < 0) || undefined}
      className={className}
    >
      <ul
        ref={listRef}
        aria-label={label}
        className="relative"
        style={{ height: Math.max(end, 1) }}
      >
        {virtualizer.getVirtualItems().map((item) => {
          const issue = items[item.index];
          return (
            issue && (
              <li
                key={item.key}
                ref={virtualizer.measureElement}
                data-index={item.index}
                className="absolute inset-x-0 top-0"
                style={{ transform: `translateY(${item.start - margin}px)` }}
              >
                {render(issue)}
              </li>
            )
          );
        })}
        {slot !== null && (
          <li
            aria-hidden="true"
            className="pointer-events-none absolute inset-x-0 z-20 h-0.5 rounded-full bg-primary"
            style={{ top: before ? before.start - margin - gap / 2 - 1 : end + gap / 2 - 1 }}
          />
        )}
      </ul>
    </div>
  );
}

/** Props for the link of a draggable issue. Space on it starts a drag. */
export interface DragLink {
  ref: (element: HTMLElement | null) => void;
  "aria-describedby": string | undefined;
}

/** Makes a card or row draggable. Spread item on its box and link on the link that opens it. */
export function useIssueDrag(issue: Issue, enabled: boolean) {
  const moving = use(MovingContext).has(issue.id);
  const { attributes, listeners, setNodeRef, setActivatorNodeRef } = useDraggable({
    id: issue.id,
    data: { issue },
    disabled: !enabled,
  });
  const link: DragLink = {
    ref: setActivatorNodeRef,
    "aria-describedby": enabled ? attributes["aria-describedby"] : undefined,
  };
  /** Buttons, fields and the menus they open do not start a drag. */
  const start = (name: string) => (event: SyntheticEvent) => {
    const target = event.target as Element;
    const isHandle =
      event.currentTarget.contains(target) && !target.closest("[data-controls], input");
    if (isHandle) listeners?.[name]?.(event);
  };
  const item = {
    ref: setNodeRef,
    onMouseDown: start("onMouseDown"),
    onTouchStart: start("onTouchStart"),
    onKeyDown: start("onKeyDown"),
  };
  return { moving, item, link };
}
