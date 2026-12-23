import { useCallback, useRef } from "react";

/** What had the focus before the element that has it now. */
let previous: EventTarget | null = null;
document.addEventListener("focusin", (event) => {
  previous = event.relatedTarget;
});

/**
 * An item of a menu is gone when the dialog that it opens closes. The button of the menu names it,
 * and for a menu in another one that is an item again.
 */
function remaining(element: EventTarget | null): EventTarget | null {
  if (!(element instanceof Element)) return element;
  const name = element.closest("[role=menu]")?.getAttribute("aria-labelledby");
  const opener = name ? document.getElementById(name) : null;
  return opener && opener !== element ? remaining(opener) : element;
}

/**
 * Gives the focus back to where it was when a dialog closes. The library does so only for dialogs
 * with a trigger of their own, not for those that a key, a menu or other code opens.
 */
export function useReturnFocus(onCloseAutoFocus?: (event: Event) => void) {
  const before = useRef<EventTarget | null>(null);
  // Called when the content is there, before the library moves the focus into it.
  const ref = useCallback((content: HTMLElement | null) => {
    if (!content) return;
    const active = document.activeElement;
    // A field with autoFocus has taken it already.
    before.current = remaining(content.contains(active) ? previous : active);
  }, []);
  return {
    ref,
    onCloseAutoFocus: (event: Event) => {
      onCloseAutoFocus?.(event);
      const element = before.current;
      if (event.defaultPrevented || element === document.body) return;
      if (!(element instanceof HTMLElement) || !element.isConnected) return;
      event.preventDefault();
      element.focus({ preventScroll: true });
    },
  };
}

/** For onOpenAutoFocus, where the first button would be chosen and show its tooltip. */
export function focusContent(event: Event) {
  event.preventDefault();
  if (event.currentTarget instanceof HTMLElement) event.currentTarget.focus();
}
