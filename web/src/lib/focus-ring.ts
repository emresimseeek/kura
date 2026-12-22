/**
 * Decides who sees the ring around what has the focus: somebody who walks through the app with Tab
 * or the arrow keys, and nobody else. The browser guesses with :focus-visible, and says yes too
 * after Escape has closed a menu, after a shortcut and when a program moves the focus.
 *
 * The root element carries the answer as data-focus-ring, and the variant focus-visible in
 * index.css reads it. Until this runs there is no mark, and the guess of the browser counts.
 */
const root = document.documentElement;

/** For keys that go from item to item, such as J and K. Without the ring nobody sees where they are. */
export function showFocusRing() {
  root.dataset.focusRing = "on";
}

function hideFocusRing() {
  root.dataset.focusRing = "off";
}

const isPlainArrow = (event: KeyboardEvent) =>
  event.key.startsWith("Arrow") && !event.shiftKey && !event.altKey;

/** In a text with formats, Tab may move a list item instead of the focus. */
const isInText = (target: EventTarget | null) =>
  target instanceof Element && target.closest("[contenteditable='true']") !== null;

/** Starts to watch keys and pointers. The answer stops it. */
export function watchFocusRing(): () => void {
  /** Whether the last thing the person did was a key that moves the focus. */
  let walks = false;

  const onKeyDown = (event: KeyboardEvent) => {
    const withCommand = event.ctrlKey || event.metaKey;
    const isTab = event.key === "Tab" && !withCommand;
    walks = isTab || (isPlainArrow(event) && !withCommand);
    // Also where Tab has nowhere to go, such as in a dialog with one button.
    if (isTab && !isInText(event.target)) showFocusRing();
  };
  // An arrow counts only when it moves the focus, and not in a text or where it scrolls.
  const onFocusIn = () => {
    if (walks) showFocusRing();
  };
  const onPointerDown = () => {
    walks = false;
    hideFocusRing();
  };

  hideFocusRing();
  // In the capture phase, because a widget may keep an event for itself.
  window.addEventListener("keydown", onKeyDown, true);
  window.addEventListener("focusin", onFocusIn, true);
  window.addEventListener("pointerdown", onPointerDown, true);
  return () => {
    window.removeEventListener("keydown", onKeyDown, true);
    window.removeEventListener("focusin", onFocusIn, true);
    window.removeEventListener("pointerdown", onPointerDown, true);
    delete root.dataset.focusRing;
  };
}
