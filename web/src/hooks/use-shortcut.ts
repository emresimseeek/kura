import { useEffect, useEffectEvent } from "react";

interface Shortcut {
  key: string;
  mod: boolean;
  shift: boolean;
}

function parse(keys: string): Shortcut {
  const parts = keys.toLowerCase().split("+");
  return { key: parts.at(-1) ?? "", mod: parts.includes("mod"), shift: parts.includes("shift") };
}

function isTyping(target: EventTarget | null): boolean {
  if (!(target instanceof HTMLElement)) return false;
  return (
    target.closest("input, textarea, select, [contenteditable]:not([contenteditable='false'])") !==
    null
  );
}

/** Open menus and dialogs keep their keys for themselves. */
function isInOverlay(target: EventTarget | null): boolean {
  return (
    target instanceof HTMLElement &&
    target.closest("[role='dialog'], [role='alertdialog'], [role='menu'], [role='listbox']") !==
      null
  );
}

/**
 * Runs a handler for a key such as "c", "j", "shift+x" or "mod+k" (Cmd on a Mac, Ctrl elsewhere).
 * Keys without mod do nothing while someone types, or inside a dialog or menu.
 */
export function useShortcut(
  keys: string,
  handler: (event: KeyboardEvent) => void,
  options: { enabled?: boolean } = {},
) {
  const { enabled = true } = options;
  const onMatch = useEffectEvent(handler);

  useEffect(() => {
    if (!enabled) return;
    const shortcut = parse(keys);
    const onKeyDown = (event: KeyboardEvent) => {
      if (event.defaultPrevented || event.isComposing || event.altKey) return;
      if (event.key.toLowerCase() !== shortcut.key) return;
      if ((event.metaKey || event.ctrlKey) !== shortcut.mod) return;
      // "?" already needs shift on most keyboards, so shift only counts for letters.
      if (/^[a-z]$/.test(shortcut.key) && event.shiftKey !== shortcut.shift) return;
      if (!shortcut.mod && (isTyping(event.target) || isInOverlay(event.target))) return;
      event.preventDefault();
      onMatch(event);
    };
    window.addEventListener("keydown", onKeyDown);
    return () => window.removeEventListener("keydown", onKeyDown);
  }, [keys, enabled]);
}
