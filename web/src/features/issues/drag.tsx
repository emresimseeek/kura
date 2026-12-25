import {
  type Active,
  type Announcements,
  DndContext,
  type DragEndEvent,
  DragOverlay,
  type DragStartEvent,
  KeyboardCode,
  type KeyboardCoordinateGetter,
  KeyboardSensor,
  type KeyboardSensorOptions,
  type KeyboardSensorProps,
  MouseSensor,
  TouchSensor,
  useDndContext,
  useDraggable,
  useSensor,
  useSensors,
} from "@dnd-kit/core";
import { defaultRangeExtractor, useVirtualizer, type VirtualItem } from "@tanstack/react-virtual";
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
import {
  cancelActiveGlide,
  glideDroppedCard,
  LiftedOverlay,
  type OverlayMotionHandle,
  revertActiveGlide,
} from "@/components/lifted-overlay";
import { useShortcut } from "@/hooks/use-shortcut";
import { t } from "@/i18n";
import { cardShift, cellHeightDelta, type GlideKind, placeholderTop } from "@/lib/drag-motion";
import { prefersReducedMotion } from "@/lib/motion";
import { scrollbarWidth } from "@/lib/scrollbar";
import { cn } from "@/lib/utils";
import { followIssue } from "./actions/current";
import { holdTolerance } from "./actions/item-menu";
import { focusedIssue, focusIssue, type Selection } from "./selection";

/** What a cell can tell about itself, including the issues it does not render. */
interface Cell {
  row: number;
  column: number;
  items: Issue[];
  /** The box of the cell that scrolls its issues. Without one they scroll with the area. */
  own: HTMLElement | null;
  box: () => DOMRect | undefined;
  /** The place between issues at a height in the window: 0 is before the first one. */
  slotAt: (y: number) => number;
  /** A height in the window that leads to a place. */
  heightOf: (slot: number) => number;
  scrollTo: (index: number) => void;
  /** Scrolls as little as needed until a place between the issues is in sight. */
  show: (slot: number) => void;
}

interface Target {
  cell: string;
  slot: number;
}

interface Area {
  name: string;
  scroller: HTMLElement | null;
  /** Changes whenever a cell changes its size, because that moves the cells below it. */
  layout: number;
  observer: ResizeObserver;
  cells: Map<string, Cell>;
  target: Target | null;
  active: string | null;
  activeHeight: number;
  keyboardDrag: boolean;
  movingIds: ReadonlySet<string>;
  settlingId: string | null;
  allowed: (cell: string) => boolean;
  ordered: boolean;
}

const AreaContext = createContext<Area | null>(null);
const MovingContext = createContext<ReadonlySet<string>>(new Set());

/**
 * Where areas and cells were scrolled to, and how high their issues were. Who comes back to a
 * screen finds it as it was.
 */
const kept = new Map<string, { left: number; top: number; items: VirtualItem[] }>();

export interface DragAreaHandle {
  /** Scrolls until the issue is rendered. */
  reveal: (id: string) => void;
  /** Glides a recently dropped issue calmly back to its source cell when a write is refused. */
  revert?: (id: string) => void;
}

interface DragAreaProps {
  ref: Ref<DragAreaHandle>;
  /** Under which its scroll positions are kept while other screens are open. */
  name: string;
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
  /** "exact" glides into matching cards; "fade" tapers into differently shaped rows. */
  overlayMorph?: "exact" | "fade";
  /** Rounded corner class for the lifted overlay shadow. */
  overlayClassName?: string;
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
 * Moves an issue with the arrow keys. The one it is made from scrolls too, but only what is around
 * the place the issue came from. Here the coordinates come with everything scrolled already.
 */
class PlaceKeyboardSensor extends KeyboardSensor {
  constructor(props: KeyboardSensorProps) {
    const { context } = props;
    super({
      ...props,
      context: {
        get current() {
          return { ...context.current, scrollableAncestors: [] };
        },
      },
    });
  }
}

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

/** Near an edge, in pixels, dragging scrolls: this many in a second at most. */
const edge = { room: 64, speed: 1100 };

interface Pointer {
  x: number;
  y: number;
  /** How far it has been to each side since the drag began. */
  left: number;
  right: number;
  top: number;
  bottom: number;
}

function pointerAt(event: Event): { x: number; y: number } | null {
  const from = "touches" in event ? (event as TouchEvent).touches[0] : (event as MouseEvent);
  return from ? { x: from.clientX, y: from.clientY } : null;
}

/**
 * How much a pointer between two edges pulls: from -1 at the first one to 1 at the last one. It
 * has to move towards an edge first, so that nothing runs off when an issue is picked up there.
 */
function pull(at: number, from: number, to: number, [least, most]: [number, number]): number {
  const room = Math.min(edge.room, (to - from) / 5);
  const moved = 8;
  if (at < from + room && most - at >= moved) return -Math.min(1, (from + room - at) / room);
  if (at > to - room && at - least >= moved) return Math.min(1, (at - to + room) / room);
  return 0;
}

const clamp = (value: number, least: number, most: number) =>
  Math.min(most, Math.max(least, value));

/** Scrolls to one side if there is more, and says whether there was. */
function scrollOn(element: HTMLElement, side: "scrollLeft" | "scrollTop", by: number): boolean {
  const before = element[side];
  element[side] += by;
  return element[side] !== before;
}

/** The part of a scroll box that nothing covers, as its scroll padding says. */
function freeView(element: HTMLElement) {
  const { left, right, top, bottom } = element.getBoundingClientRect();
  const style = getComputedStyle(element);
  // "auto" without any.
  const padding = (value: string) => Number.parseFloat(value) || 0;
  return {
    left: left + padding(style.scrollPaddingLeft),
    right: right - padding(style.scrollPaddingRight),
    top: top + padding(style.scrollPaddingTop),
    bottom: bottom - padding(style.scrollPaddingBottom),
  };
}

/** How far to scroll for a stretch to be between two edges. The start wins if it is too long. */
function distance(start: number, end: number, from: number, to: number): number {
  if (start < from || end - start > to - from) return start - from;
  return Math.max(0, end - to);
}

/** Runs in the second frame from now, when what changed just now is drawn. */
const afterRender = (run: () => void) => requestAnimationFrame(() => requestAnimationFrame(run));

const issueOf = (active: Active) => active.data.current?.issue as Issue | undefined;

function findIssueNode(id: string): HTMLElement | null {
  return (
    document
      .querySelector<HTMLElement>(`[data-issue="${CSS.escape(id)}"]`)
      ?.closest<HTMLElement>("[data-issue-item]") ?? null
  );
}

function cellOfNode(node: HTMLElement | null): string | null {
  return node?.closest("[data-cell]")?.getAttribute("data-cell") ?? null;
}

function contains(box: DOMRect | undefined, x: number, y: number): boolean {
  return box !== undefined && x >= box.left && x <= box.right && y >= box.top && y <= box.bottom;
}

/**
 * The scrolling part of the board and the backlog. Its cells scroll with it or by themselves, and
 * dragging near an edge scrolls whatever goes on there. The place to drop is worked out from the
 * measured positions of all issues, so it is exact even next to issues that are not rendered.
 */
export function DragArea({
  ref,
  name,
  selection,
  canDrop,
  ordered = true,
  onDrop,
  cellName,
  renderOverlay,
  overlayMorph = "exact",
  overlayClassName = "rounded-lg",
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
  const [activeHeight, setActiveHeight] = useState(98);
  const [keyboardDrag, setKeyboardDrag] = useState(false);
  const [settlingId, setSettlingId] = useState<string | null>(null);
  const [moving, setMoving] = useState<Issue[]>([]);
  const [target, setTarget] = useState<Target | null>(null);
  const overlayMotion = useRef<OverlayMotionHandle>(null);
  const lastDrop = useRef<{
    id: string;
    sourceCell: string;
    targetCell: string;
    at: number;
  } | null>(null);
  // Drag events and announcements arrive before the next render, so they read the target here.
  const latest = useRef<Target | null>(null);
  // The keyboard asks the functions of the render in which the drag began.
  const taken = useRef<Issue[]>([]);
  const keys = useRef<ReturnType<typeof queueKeys> | null>(null);
  const pointer = useRef<Pointer | null>(null);
  const dragged = useRef<Active["rect"] | null>(null);
  /** Where the mouse or a finger took an issue. Null while nothing or a key drags. */
  const [grip, setGrip] = useState<{ x: number; y: number } | null>(null);

  const latestName = useRef(name);
  useLayoutEffect(() => {
    latestName.current = name;
  }, [name]);
  const [attach] = useState(() => (element: HTMLDivElement) => {
    const forget = measureArea(element);
    const before = kept.get(name);
    // The cells are as high as they were, so there is enough to scroll.
    if (before) element.scrollTo(before.left, before.top);
    setScroller(element);
    return () => {
      forget();
      kept.set(latestName.current, {
        left: element.scrollLeft,
        top: element.scrollTop,
        items: [],
      });
      setScroller(null);
    };
  });
  useOpenIssueInSight(scroller);

  useEffect(() => () => observer.disconnect(), [observer]);
  useEffect(() => () => keys.current?.stop(), []);

  const reveal = (id: string) => {
    for (const cell of cells.values()) {
      const index = cell.items.findIndex((issue) => issue.id === id);
      if (index >= 0) cell.scrollTo(index);
    }
  };
  const sourceCellOf = (id: string): string | null => {
    for (const [cellId, cell] of cells) {
      if (cell.items.some((item) => item.id === id)) return cellId;
    }
    return null;
  };

  const clearSettling = (issueId: string) =>
    setSettlingId((current) => (current === issueId ? null : current));

  const revert = (id: string) => {
    const last = lastDrop.current;
    if (!last || last.id !== id) return;
    lastDrop.current = null;
    if (performance.now() - last.at > 10_000) return;
    if (prefersReducedMotion()) {
      clearSettling(id);
      return;
    }
    const isInSource = (el: HTMLElement) => cellOfNode(el) === last.sourceCell;
    if (
      revertActiveGlide(id, {
        findTarget: () => findIssueNode(id),
        isInExpectedCell: isInSource,
        morph: overlayMorph,
        onSettled: () => clearSettling(id),
      })
    ) {
      return;
    }
    const landed = findIssueNode(id);
    if (!landed || cellOfNode(landed) === last.sourceCell) return;
    const hideViaState = overlayMorph === "exact";
    if (hideViaState) setSettlingId(id);
    glideDroppedCard({
      id,
      snapshot: { node: landed, wrapper: null, tilt: 0, lifted: false },
      kind: "cancel",
      findTarget: () => findIssueNode(id),
      isInExpectedCell: isInSource,
      morph: overlayMorph,
      hideTarget: !hideViaState,
      onSettled: hideViaState ? () => clearSettling(id) : undefined,
    });
  };

  useImperativeHandle(ref, () => ({ reveal, revert }));

  /**
   * Gives the focus back to an issue that a key let go of. It may be far away from the place the
   * drag has scrolled to, and then it is rendered no more.
   */
  const refocus = (id: string) => {
    if (document.activeElement !== document.body) return;
    reveal(id);
    afterRender(() => focusIssue(id));
  };

  const [announcement, setAnnouncement] = useState("");
  const aim = (next: Target | null) => {
    if (latest.current?.cell === next?.cell && latest.current?.slot === next?.slot) return;
    latest.current = next;
    setTarget(next);
  };

  const start = (event: DragStartEvent) => {
    cancelActiveGlide();
    lastDrop.current = null;
    const issue = issueOf(event.active);
    if (!issue) return;
    taken.current = selection.has(issue.id) ? selection.issues : [issue];
    const isKeyboard = event.activatorEvent instanceof KeyboardEvent;
    setActive(issue);
    setActiveHeight(event.active.rect.current.initial?.height ?? 98);
    setKeyboardDrag(isKeyboard);
    setMoving(taken.current);
    dragged.current = event.active.rect;
    if (isKeyboard) keys.current = queueKeys();
    else setGrip(pointerAt(event.activatorEvent));
    for (const [id, cell] of cells) {
      const slot = cell.items.findIndex((item) => item.id === issue.id);
      if (slot >= 0) aim({ cell: id, slot });
    }
  };

  /** The cell at a point of the window. One row of cells that scroll takes the whole height. */
  const cellAt = (x: number, y: number) => {
    const row = [...cells.values()].every((cell) => cell.row === 0 && cell.own !== null);
    return [...cells].find(([, cell]) => {
      const box = cell.box();
      return contains(box, x, row && box ? box.top : y);
    });
  };

  /** Aims at the place below the middle of the dragged issue, or below the pointer. */
  const aimAtPointer = () => {
    const rect = dragged.current?.current.translated;
    const at = pointer.current;
    if (!rect || !at || !scroller) return;
    const view = scroller.getBoundingClientRect();
    if (!contains(view, at.x, at.y)) return aim(null);
    const y = clamp(rect.top + rect.height / 2, view.top, view.bottom);
    // The free room at the sides belongs to the first and the last column.
    const free = freeView(scroller);
    const x = clamp(at.x, free.left, free.right);
    const found = cellAt(rect.left + rect.width / 2, y) ?? cellAt(x, y) ?? cellAt(x, at.y);
    if (!found || !canDrop(found[0], moving)) return aim(null);
    aim({ cell: found[0], slot: ordered ? found[1].slotAt(y) : 0 });
  };

  /** Scrolls the area and the cell below the pointer while it is near their edges. */
  const scrollAlong = (rest: { x: number; y: number }, seconds: number) => {
    const at = pointer.current;
    if (!at || !scroller) return;
    /** Whole pixels only. What is left of them counts in the next frame. */
    const step = (side: "x" | "y", force: number) => {
      rest[side] = force === 0 ? 0 : rest[side] + force * edge.speed * seconds;
      const whole = Math.trunc(rest[side]);
      rest[side] -= whole;
      return whole;
    };
    const view = freeView(scroller);
    const down: [number, number] = [at.top, at.bottom];
    scrollOn(
      scroller,
      "scrollLeft",
      step("x", pull(at.x, view.left, view.right, [at.left, at.right])),
    );
    const outer = pull(at.y, view.top, view.bottom, down);
    const goesOn =
      outer < 0
        ? scroller.scrollTop > 0
        : scroller.scrollTop < scroller.scrollHeight - scroller.clientHeight - 1;
    if (outer !== 0 && goesOn && getComputedStyle(scroller).overflowY !== "hidden") {
      scrollOn(scroller, "scrollTop", step("y", outer));
      return;
    }
    const found = cellAt(at.x, at.y);
    const own = found?.[1].own;
    if (!found || !own || !canDrop(found[0], moving)) return;
    const box = own.getBoundingClientRect();
    const inner = pull(at.y, Math.max(box.top, view.top), Math.min(box.bottom, view.bottom), down);
    scrollOn(own, "scrollTop", step("y", inner));
  };

  const onFrame = useEffectEvent(scrollAlong);
  const onScroll = useEffectEvent(aimAtPointer);
  useEffect(() => {
    if (!grip || !scroller) return;
    const { x, y } = grip;
    pointer.current = { x, y, left: x, right: x, top: y, bottom: y };
    const onMove = (event: Event) => {
      const next = pointerAt(event);
      const before = pointer.current;
      if (!next || !before) return;
      pointer.current = {
        ...next,
        left: Math.min(before.left, next.x),
        right: Math.max(before.right, next.x),
        top: Math.min(before.top, next.y),
        bottom: Math.max(before.bottom, next.y),
      };
    };
    const rest = { x: 0, y: 0 };
    let last = performance.now();
    let frame = requestAnimationFrame(function run(now) {
      // After a pause it goes on slowly instead of jumping.
      onFrame(rest, Math.min(0.05, Math.max(0, now - last) / 1000));
      last = now;
      frame = requestAnimationFrame(run);
    });
    // Also when the wheel scrolls, the place below the pointer is another one.
    const scrolled = () => onScroll();
    const listen = { capture: true, passive: true };
    window.addEventListener("mousemove", onMove, listen);
    window.addEventListener("touchmove", onMove, listen);
    scroller.addEventListener("scroll", scrolled, listen);
    return () => {
      cancelAnimationFrame(frame);
      window.removeEventListener("mousemove", onMove, listen);
      window.removeEventListener("touchmove", onMove, listen);
      scroller.removeEventListener("scroll", scrolled, listen);
      pointer.current = null;
    };
  }, [grip, scroller]);

  const glideCurrent = ({
    issueId,
    kind,
    expectedCell,
    placeholderRect,
    sameCell,
  }: {
    issueId: string;
    kind: GlideKind;
    expectedCell: string | null;
    placeholderRect: DOMRect | null;
    sameCell: boolean;
  }) => {
    if (keys.current || prefersReducedMotion()) return;
    const snapshot = overlayMotion.current?.read();
    if (!snapshot) return;
    const hideViaState = overlayMorph === "exact";
    if (hideViaState) setSettlingId(issueId);
    const isInExpectedCell = expectedCell
      ? (el: HTMLElement) => {
          if (cellOfNode(el) !== expectedCell) return false;
          // Within the same column, wait until the node actually sits near the dropped slot.
          if (sameCell && placeholderRect) {
            return Math.abs(el.getBoundingClientRect().top - placeholderRect.top) <= 8;
          }
          return true;
        }
      : undefined;
    glideDroppedCard({
      id: issueId,
      snapshot,
      kind,
      placeholderRect,
      findTarget: () => findIssueNode(issueId),
      isInExpectedCell,
      morph: overlayMorph,
      hideTarget: !hideViaState,
      onSettled: hideViaState ? () => clearSettling(issueId) : undefined,
    });
  };

  const stop = () => {
    if (keys.current && active) {
      const { id } = active;
      afterRender(() => refocus(id));
    }
    keys.current?.stop();
    keys.current = null;
    dragged.current = null;
    setGrip(null);
    setAnnouncement("");
    setActive(null);
    setKeyboardDrag(false);
    setMoving([]);
    aim(null);
  };

  const cancel = () => {
    if (active) {
      const sourceCell = sourceCellOf(active.id);
      glideCurrent({
        issueId: active.id,
        kind: "cancel",
        expectedCell: sourceCell,
        placeholderRect: null,
        sameCell: false,
      });
    }
    stop();
  };

  const drop = ({ delta }: DragEndEvent) => {
    const droppedId = active?.id;
    const sourceCell = droppedId ? sourceCellOf(droppedId) : null;
    // Letting go without a move opens the menu of the issue on touch screens.
    const still = Math.hypot(delta.x, delta.y) <= holdTolerance;
    const place = still ? null : latest.current;
    const cell = place && cells.get(place.cell);
    let didMove = false;
    let placeholderRect: DOMRect | null = null;
    if (place && cell) {
      const ids = new Set(moving.map((issue) => issue.id));
      const after = cell.items.slice(0, place.slot).findLast((issue) => !ids.has(issue.id));
      const from = cell.items.findIndex((issue) => ids.has(issue.id));
      const unmoved = moving.length === 1 && from >= 0 && cell.items[from - 1] === after;
      if (!ordered || !unmoved) {
        didMove = true;
        // Read the soft field rect before stop() clears the drag state; never use thin 2 px lines.
        placeholderRect =
          document
            .querySelector<HTMLElement>('[data-drop-placeholder="field"]')
            ?.getBoundingClientRect() ?? null;
        if (droppedId && sourceCell && !keys.current) {
          lastDrop.current = {
            id: droppedId,
            sourceCell,
            targetCell: place.cell,
            at: performance.now(),
          };
        }
        if (keys.current && active) followIssue(active.id);
        onDrop(place.cell, moving, after ?? null);
      }
    }
    if (droppedId) {
      glideCurrent({
        issueId: droppedId,
        kind: didMove ? "drop" : "unchanged",
        expectedCell: didMove && place ? place.cell : sourceCell,
        placeholderRect,
        sameCell: Boolean(didMove && place && sourceCell === place.cell),
      });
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
    next.show(slot);
    const box = next.box();
    if (!box) return;
    const name = [...cells].find(([, item]) => item === next)?.[0];
    if (name !== undefined) aim({ cell: name, slot: ordered ? slot : 0 });
    setAnnouncement(describePlace(taken.current.find((issue) => issue.id === id)?.key ?? ""));
    return {
      x: box.left + (box.width - rect.width) / 2,
      y: next.heightOf(slot) - rect.height / 2,
    };
  };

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
    useSensor(PlaceKeyboardSensor, keyboard),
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
    // The keys say it themselves, because scrolling alone can bring the next place.
    onDragMove: (event) =>
      keys.current ? undefined : describePlace(issueOf(event.active)?.key ?? ""),
    onDragOver: () => undefined,
    onDragEnd: (event) => t("issues.drag.dropped", { key: issueOf(event.active)?.key ?? "" }),
    onDragCancel: (event) => t("issues.drag.cancelled", { key: issueOf(event.active)?.key ?? "" }),
  };

  const activeId = active?.id ?? null;
  const movingIds = useMemo(() => new Set(moving.map((issue) => issue.id)), [moving]);
  const area: Area = {
    name,
    scroller,
    layout,
    observer,
    cells,
    target,
    active: activeId,
    activeHeight,
    keyboardDrag,
    movingIds,
    settlingId,
    allowed: (cell) => activeId === null || canDrop(cell, moving),
    ordered,
  };

  return (
    <DndContext
      sensors={sensors}
      accessibility={{
        announcements,
        screenReaderInstructions: { draggable: t("issues.drag.instructions") },
      }}
      onDragStart={start}
      onDragMove={() => aimAtPointer()}
      // It would scroll only what is around the place the issue came from.
      autoScroll={false}
      onDragEnd={drop}
      onDragCancel={cancel}
    >
      <WhenMeasured run={() => keys.current?.ready()} />
      <AreaContext value={area}>
        <MovingContext value={movingIds}>
          <div
            ref={attach}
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
        <DragOverlay dropAnimation={null} transition="none">
          {active && (
            <LiftedOverlay
              motionRef={overlayMotion}
              keyboard={keyboardDrag}
              className={overlayClassName}
            >
              {renderOverlay(active)}
              {moving.length > 1 && (
                <span className="absolute -top-2 -right-2 rounded-md bg-primary px-1.5 text-primary-foreground text-xs tabular-nums">
                  {moving.length}
                </span>
              )}
            </LiftedOverlay>
          )}
        </DragOverlay>,
        document.body,
      )}
    </DndContext>
  );
}

/**
 * Tells what is in the area its size as --area-width and --area-height, also beside scroll bars,
 * and the room of one of those as --scrollbar. Container units would say the same, but with them
 * the browser works out the styles of every cell once more in every frame of scrolling.
 */
function measureArea(element: HTMLElement): () => void {
  const { style } = element;
  const measure = () => {
    style.setProperty("--area-width", `${element.offsetWidth}px`);
    style.setProperty("--area-height", `${element.offsetHeight}px`);
  };
  style.setProperty("--scrollbar", `${scrollbarWidth()}px`);
  measure();
  const observer = new ResizeObserver(measure);
  observer.observe(element);
  return () => observer.disconnect();
}

/**
 * An issue that opens beside the area takes room from it. The column of that issue stays in sight,
 * and once there is room again the area goes back to where it was.
 */
function useOpenIssueInSight(scroller: HTMLElement | null) {
  useEffect(() => {
    if (!scroller) return;
    let width = scroller.clientWidth;
    let moved: { from: number; to: number } | null = null;
    const observer = new ResizeObserver(() => {
      const before = width;
      width = scroller.clientWidth;
      if (width < before) {
        const box = scroller
          .querySelector("[data-issue][aria-current]")
          ?.closest("[data-cell]")
          ?.getBoundingClientRect();
        if (!box) return;
        const from = moved?.from ?? scroller.scrollLeft;
        const view = freeView(scroller);
        const by = distance(box.left, box.right, view.left, view.right);
        if (by !== 0 && scrollOn(scroller, "scrollLeft", by)) {
          moved = { from, to: scroller.scrollLeft };
        }
      } else if (width > before && moved) {
        // Not when someone went somewhere else meanwhile.
        const end = scroller.scrollWidth - scroller.clientWidth;
        if (Math.abs(scroller.scrollLeft - Math.min(moved.to, end)) <= 1) {
          scroller.scrollLeft = moved.from;
        }
        moved = null;
      }
    });
    observer.observe(scroller);
    return () => observer.disconnect();
  }, [scroller]);
}

/**
 * Whether something in the area is in sight or less than half the height of the area away. Cells further
 * off can be idle.
 */
export function useNear(): [ref: (element: HTMLElement | null) => void, near: boolean] {
  const { scroller } = useArea();
  const [element, setElement] = useState<HTMLElement | null>(null);
  const [near, setNear] = useState(false);
  useLayoutEffect(() => {
    if (!element || !scroller) return;
    // At once, or the first picture would have empty cells.
    const box = element.getBoundingClientRect();
    const view = scroller.getBoundingClientRect();
    setNear(box.top < view.bottom + view.height / 2 && box.bottom > view.top - view.height / 2);
    const observer = new IntersectionObserver(
      (entries) => setNear(entries.at(-1)?.isIntersecting ?? false),
      { root: scroller, rootMargin: "50% 0px" },
    );
    observer.observe(element);
    return () => observer.disconnect();
  }, [element, scroller]);
  return [setElement, near];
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
  /** The issues scroll inside the cell, which takes its height from what is around it. */
  scrolls?: boolean;
  /** Stays above the issues of a cell that scrolls. */
  head?: ReactNode;
  /** How many issues beyond the visible ones are rendered on both sides. */
  overscan?: number;
  /** Of the box that scrolls. */
  scrollerClassName?: string;
  /** Of what scrolls, for example the room around the issues. */
  contentClassName?: string;
  /** Out of sight: the cell keeps its height but renders no issues. */
  idle?: boolean;
  /** "field" opens an empty soft slot between cards; "line" keeps a thin marker for compact rows. */
  placeholder?: "field" | "line";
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
  scrolls = false,
  head,
  overscan = 6,
  scrollerClassName,
  contentClassName,
  idle = false,
  placeholder = "line",
}: IssueCellProps) {
  const area = useArea();
  const { cells, observer, scroller } = area;
  const boxRef = useRef<HTMLDivElement>(null);
  const listRef = useRef<HTMLUListElement>(null);
  const [own, setOwn] = useState<HTMLElement | null>(null);
  const [margin, setMargin] = useState(0);
  /** The issue that somebody looks for. It is rendered wherever it is, so that it takes the focus. */
  const [wanted, setWanted] = useState<string>();
  const indexOf = (issueId: string | null | undefined) =>
    issueId ? items.findIndex((issue) => issue.id === issueId) : -1;
  const activeIndex = indexOf(area.active);
  const wantedIndex = indexOf(wanted);

  const keptName = `${area.name}:${id}`;
  const [before] = useState(() => ({
    top: kept.get(scrolls ? keptName : area.name)?.top ?? 0,
    items: kept.get(keptName)?.items ?? [],
  }));

  const virtualizer = useVirtualizer({
    count: items.length,
    getScrollElement: () => (scrolls ? own : scroller),
    estimateSize: () => estimate,
    getItemKey: (index) => items[index]?.id ?? index,
    gap,
    overscan,
    scrollMargin: scrolls ? 0 : margin,
    initialOffset: before.top,
    initialMeasurementsCache: before.items,
    useFlushSync: false,
    rangeExtractor: (range) => {
      const visible = idle ? [] : defaultRangeExtractor(range);
      // The dragged issue must stay in the page, or the drag would end.
      const held = [activeIndex, wantedIndex].filter(
        (index) => index >= 0 && !visible.includes(index),
      );
      if (held.length === 0) return visible;
      return [...new Set([...visible, ...held])].sort((a, b) => a - b);
    },
  });

  const keep = useEffectEvent(() => {
    kept.set(keptName, { left: 0, top: own?.scrollTop ?? 0, items: virtualizer.takeSnapshot() });
  });
  useLayoutEffect(() => () => keep(), []);

  // Not after scrolling, which moves nothing in the area and renders this many times a second.
  // biome-ignore lint/correctness/useExhaustiveDependencies: another area or list moves the cell
  useLayoutEffect(() => {
    const list = listRef.current;
    if (scrolls || !list || !scroller) return;
    const top = list.getBoundingClientRect().top - scroller.getBoundingClientRect().top;
    setMargin(Math.round(top + scroller.scrollTop));
  }, [scrolls, scroller, area, items]);

  useLayoutEffect(() => {
    const places = virtualizer.measurementsCache;
    const first = scrolls ? 0 : margin;
    const top = () => listRef.current?.getBoundingClientRect().top ?? 0;
    const heightOf = (slot: number) => {
      const place = places[slot];
      const last = places.at(-1);
      return top() + 1 + (place ? place.start - first : last ? last.end - first : 0);
    };
    cells.set(id, {
      row,
      column,
      items,
      own,
      box: () => boxRef.current?.getBoundingClientRect(),
      slotAt: (y) => {
        // Above and below the box are the first and the last place that can be seen.
        const view = own?.getBoundingClientRect();
        const seen = view ? clamp(y, view.top, view.bottom) : y;
        const offset = seen - top() + first;
        const slot = places.findIndex((place) => offset < (place.start + place.end) / 2);
        return slot < 0 ? items.length : slot;
      },
      heightOf,
      scrollTo: (index) => {
        setWanted(items[index]?.id);
        virtualizer.scrollToIndex(index, { align: "center" });
        if (own) boxRef.current?.scrollIntoView({ block: "nearest", inline: "nearest" });
      },
      show: (slot) => {
        const box = boxRef.current;
        if (!box || !scroller) return;
        // The issues beside the place can be seen as well.
        const room = (view: { top: number; bottom: number }) =>
          Math.min(estimate + gap, (view.bottom - view.top) / 3);
        if (own) {
          const view = own.getBoundingClientRect();
          const y = heightOf(slot);
          own.scrollTop += distance(y - room(view), y + room(view), view.top, view.bottom);
        }
        const view = freeView(scroller);
        const cell = box.getBoundingClientRect();
        const y = heightOf(slot);
        const [from, to] = own ? [cell.top, cell.bottom] : [y - room(view), y + room(view)];
        scroller.scrollTop += distance(from, to, view.top, view.bottom);
        scroller.scrollLeft += distance(cell.left, cell.right, view.left, view.right);
      },
    });
  });

  useEffect(() => () => void cells.delete(id), [cells, id]);

  useEffect(() => {
    const box = boxRef.current;
    // The size of a cell that scrolls has nothing to do with where its issues are.
    if (!box || scrolls) return;
    observer.observe(box);
    return () => observer.unobserve(box);
  }, [observer, scrolls]);

  const over = area.target?.cell === id;
  const slot = over && area.ordered ? (area.target?.slot ?? null) : null;
  const end = virtualizer.getTotalSize();
  const beforeSlot = slot === null ? undefined : virtualizer.measurementsCache[slot];
  const first = scrolls ? 0 : margin;
  const fieldMode = placeholder === "field";
  const dragging = area.active !== null;
  const keepSourceInPlace = !area.ordered || area.target === null;
  const animateShift = fieldMode && dragging && !area.keyboardDrag && !prefersReducedMotion();

  const movingIndices = useMemo(() => {
    if (!fieldMode || area.movingIds.size === 0) return [];
    const found: number[] = [];
    for (let index = 0; index < items.length; index += 1) {
      const issue = items[index];
      if (issue && area.movingIds.has(issue.id)) found.push(index);
    }
    return found;
  }, [fieldMode, area.movingIds, items]);

  const movingHeights = movingIndices.map(
    (index) => virtualizer.measurementsCache[index]?.size ?? estimate,
  );
  const fieldHeight = area.activeHeight || estimate;
  const heightDelta =
    fieldMode && dragging && area.ordered
      ? cellHeightDelta({
          count: items.length,
          isTarget: over,
          movingHeights,
          gap,
          fieldHeight,
          keepSourceInPlace,
        })
      : 0;
  const fieldTop =
    slot !== null && fieldMode
      ? placeholderTop({
          count: items.length,
          slot,
          slotStart: beforeSlot ? beforeSlot.start - first : undefined,
          end,
          movingIndices,
          movingHeights,
          gap,
        })
      : 0;

  const list = (
    <ul
      ref={listRef}
      aria-label={label}
      className="relative"
      style={{ height: Math.max(end + heightDelta, 1) }}
    >
      {virtualizer.getVirtualItems().map((item) => {
        const issue = items[item.index];
        if (!issue) return null;
        const isMoving = area.movingIds.has(issue.id);
        const isSettling = area.settlingId === issue.id;
        const showHole = fieldMode && dragging && keepSourceInPlace && isMoving;
        const hideMoving = fieldMode && dragging && !keepSourceInPlace && isMoving;
        const shift =
          fieldMode && dragging && slot !== null
            ? cardShift({
                index: item.index,
                movingIndices,
                movingHeights,
                gap,
                isTarget: over,
                slot,
                fieldHeight,
                keepSourceInPlace,
              })
            : fieldMode && dragging && !over && !keepSourceInPlace
              ? cardShift({
                  index: item.index,
                  movingIndices,
                  movingHeights,
                  gap,
                  isTarget: false,
                  slot: 0,
                  fieldHeight,
                  keepSourceInPlace,
                })
              : 0;
        return (
          <li
            key={item.key}
            ref={virtualizer.measureElement}
            data-index={item.index}
            className="absolute inset-x-0 top-0"
            style={{ transform: `translateY(${item.start - first}px)` }}
          >
            <div
              className={cn(
                showHole && "rounded-lg bg-foreground/7 [&>*]:invisible",
                (hideMoving || isSettling) && "invisible",
              )}
              style={{
                transform: shift !== 0 ? `translateY(${shift}px)` : undefined,
                transition: animateShift
                  ? "transform var(--motion-card-move) var(--motion-ease)"
                  : undefined,
              }}
            >
              {render(issue)}
            </div>
          </li>
        );
      })}
      {slot !== null &&
        (fieldMode ? (
          <li
            aria-hidden="true"
            data-drop-placeholder="field"
            className="pointer-events-none absolute inset-x-0 top-0 rounded-lg bg-foreground/7"
            style={{
              height: fieldHeight,
              transform: `translateY(${fieldTop}px)`,
            }}
          />
        ) : (
          <li
            aria-hidden="true"
            data-drop-placeholder="line"
            className="pointer-events-none absolute inset-x-0 z-20 h-0.5 rounded-full bg-primary"
            style={{ top: beforeSlot ? beforeSlot.start - first - gap / 2 - 1 : end + gap / 2 - 1 }}
          />
        ))}
    </ul>
  );

  return (
    <div
      ref={boxRef}
      data-cell={id}
      // Without an order the whole cell is the target, unless the issue is in it already.
      data-over={(over && !area.ordered && activeIndex < 0) || undefined}
      className={cn(scrolls && "flex flex-col", className)}
    >
      {head}
      {scrolls ? (
        <div
          ref={setOwn}
          tabIndex={-1}
          // Only down: a swipe to the side moves the area around it.
          className={cn(
            "min-h-0 flex-1 overflow-y-auto overflow-x-hidden overscroll-y-contain rounded-none [scrollbar-gutter:stable]",
            scrollerClassName,
          )}
        >
          {/* The scroll bar lies in the free room beside the issues. */}
          <div className={cn("mr-[calc(var(--scrollbar)*-1)]", contentClassName)}>{list}</div>
        </div>
      ) : (
        list
      )}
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
  const describedBy = enabled ? attributes["aria-describedby"] : undefined;
  // Every issue hears when a drag begins or ends. With the same link its card has nothing to do.
  const link = useMemo<DragLink>(
    () => ({ ref: setActivatorNodeRef, "aria-describedby": describedBy }),
    [setActivatorNodeRef, describedBy],
  );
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
