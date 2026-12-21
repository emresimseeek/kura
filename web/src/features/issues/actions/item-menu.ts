import { useEffect, useEffectEvent } from "react";
import { type Place, placeOf } from "./request";

/** How long a finger rests on a card before letting go opens its menu, in milliseconds. */
const hold = 450;
/** How far it may move meanwhile, in pixels. Farther is scrolling or dragging. */
export const holdTolerance = 10;

const fields = "input:not([type=checkbox]), textarea, [contenteditable='true']";

function itemOf(target: EventTarget | null) {
  if (!(target instanceof Element) || target.closest(fields)) return null;
  const item = target.closest("[data-issue-item]");
  const id = item?.querySelector<HTMLElement>("[data-issue]")?.dataset.issue;
  return item && id ? { item, id } : null;
}

/**
 * Asks for the menu of a card or row: by right click, by the menu key or Shift+F10 on the
 * keyboard, and by holding a finger on it. Shift and right click leave the menu to the browser.
 */
export function useItemMenu(onOpen: (id: string, at: Place) => void) {
  const open = useEffectEvent(onOpen);

  useEffect(() => {
    let touch: { id: string; x: number; y: number; since: number } | null = null;
    let touchedAt = Number.NEGATIVE_INFINITY;

    const onContextMenu = (event: MouseEvent) => {
      const found = itemOf(event.target);
      if (!found || event.defaultPrevented || (event.shiftKey && event.button === 2)) return;
      event.preventDefault();
      // Some browsers send this while a finger is held down. Letting go opens the menu then.
      if (touch || event.timeStamp - touchedAt < 800) return;
      const { clientX: x, clientY: y } = event;
      // The menu key tells no place in some browsers.
      open(found.id, x || y ? { x, y, width: 0, height: 0 } : placeOf(found.item));
    };
    const onStart = (event: TouchEvent) => {
      const [finger] = event.touches;
      const found = event.touches.length === 1 && itemOf(event.target);
      touch =
        finger && found
          ? { id: found.id, x: finger.clientX, y: finger.clientY, since: event.timeStamp }
          : null;
    };
    const onMove = (event: TouchEvent) => {
      const [finger] = event.touches;
      if (!touch || !finger) return;
      const distance = Math.hypot(finger.clientX - touch.x, finger.clientY - touch.y);
      if (distance > holdTolerance) touch = null;
    };
    const onEnd = (event: TouchEvent) => {
      const held = touch;
      touch = null;
      touchedAt = event.timeStamp;
      if (!held || event.type !== "touchend" || event.timeStamp - held.since < hold) return;
      // Otherwise the browser would also click the link.
      event.preventDefault();
      open(held.id, { x: held.x, y: held.y, width: 0, height: 0 });
    };

    document.addEventListener("contextmenu", onContextMenu);
    document.addEventListener("touchstart", onStart, { passive: true });
    document.addEventListener("touchmove", onMove, { passive: true });
    document.addEventListener("touchend", onEnd);
    document.addEventListener("touchcancel", onEnd);
    return () => {
      document.removeEventListener("contextmenu", onContextMenu);
      document.removeEventListener("touchstart", onStart);
      document.removeEventListener("touchmove", onMove);
      document.removeEventListener("touchend", onEnd);
      document.removeEventListener("touchcancel", onEnd);
    };
  }, []);
}
