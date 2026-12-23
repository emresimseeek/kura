import type { PointerEvent as ReactPointerEvent } from "react";

/** A finger has to rest for so long, because without that it scrolls. */
const restTime = 300;
const mouseDistance = 3;
const fingerDistance = 8;
/** Near the sides the days move on by themselves. */
const edge = 48;
const fastest = 14;

interface DayDrag {
  /** The box that scrolls, and how much of it the names cover. */
  scroller: HTMLElement;
  names: number;
  /** The day at a pixel from the first one, see TimeScale. */
  dayAt: (pixel: number) => number;
  /** Called with 0 when it begins, then with each step. */
  onMove: (days: number) => void;
  onDrop: (days: number) => void;
  onCancel: () => void;
}

/** Keeps the click that ends a drag from opening what was dragged. */
function swallowClick() {
  const stop = (event: MouseEvent) => {
    event.preventDefault();
    event.stopPropagation();
  };
  window.addEventListener("click", stop, { capture: true, once: true });
  setTimeout(() => window.removeEventListener("click", stop, { capture: true }));
}

/**
 * Follows a pointer from pointerdown on, in whole days. A press without a move stays a click.
 * Escape takes it back.
 */
export function startDayDrag(event: ReactPointerEvent, options: DayDrag) {
  if (event.button !== 0 || !event.isPrimary) return;
  const { scroller, names, dayAt, onMove, onDrop, onCancel } = options;
  const element = event.currentTarget as HTMLElement;
  const { pointerId, clientX: startX, clientY: startY } = event;
  const touch = event.pointerType === "touch";
  const dayUnder = (clientX: number) =>
    dayAt(clientX - scroller.getBoundingClientRect().left - names + scroller.scrollLeft);
  const startDay = dayUnder(startX);
  const listening = new AbortController();
  const { signal } = listening;
  let x = startX;
  let days = 0;
  let active = false;
  let frame = 0;
  let rest: ReturnType<typeof setTimeout> | undefined;

  const finish = () => {
    clearTimeout(rest);
    cancelAnimationFrame(frame);
    listening.abort();
  };
  const cancel = () => {
    finish();
    if (active) onCancel();
  };
  const update = () => {
    const next = Math.round(dayUnder(x) - startDay);
    if (next === days) return;
    days = next;
    onMove(days);
  };
  const follow = () => {
    if (!element.isConnected) return cancel();
    const box = scroller.getBoundingClientRect();
    const over = Math.max(0, x - (box.right - edge)) - Math.max(0, box.left + names + edge - x);
    if (over !== 0) {
      scroller.scrollLeft += Math.sign(over) * Math.min(fastest, Math.ceil(Math.abs(over) / 4));
      update();
    }
    frame = requestAnimationFrame(follow);
  };
  const begin = () => {
    active = true;
    element.setPointerCapture(pointerId);
    onMove(0);
    follow();
  };

  if (touch) rest = setTimeout(begin, restTime);
  window.addEventListener(
    "pointermove",
    (move) => {
      if (move.pointerId !== pointerId) return;
      x = move.clientX;
      const distance = Math.hypot(x - startX, move.clientY - startY);
      if (active) update();
      else if (touch && distance > fingerDistance) finish();
      else if (!touch && distance >= mouseDistance) {
        begin();
        update();
      }
    },
    { signal },
  );
  window.addEventListener(
    "pointerup",
    (up) => {
      if (up.pointerId !== pointerId) return;
      finish();
      if (!active) return;
      swallowClick();
      onDrop(days);
    },
    { signal },
  );
  window.addEventListener("pointercancel", cancel, { signal });
  window.addEventListener("blur", cancel, { signal });
  window.addEventListener(
    "keydown",
    (key) => {
      if (key.key !== "Escape" || !active) return;
      key.preventDefault();
      key.stopPropagation();
      cancel();
      // The button is still down.
      window.addEventListener("pointerup", swallowClick, { once: true });
    },
    { signal, capture: true },
  );
  // A resting finger drags instead of scrolling, and opens no menu. Its moves go to what it touched
  // first, also when that has left the page since, like a title that moved out of its bar.
  event.target.addEventListener(
    "touchmove",
    (move) => active && move.cancelable && move.preventDefault(),
    {
      signal,
      passive: false,
    },
  );
  element.addEventListener("contextmenu", (menu) => touch && menu.preventDefault(), { signal });
}
