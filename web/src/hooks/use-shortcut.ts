import { useEffect, useEffectEvent } from "react";
import {
  characterKeys,
  isCharacterKey,
  pressedKeys,
  type ShortcutId,
  shortcuts,
} from "@/lib/shortcuts";

const textless = "[type=checkbox], [type=radio], [type=button], [type=submit], [type=reset]";

function isTyping(target: EventTarget | null): boolean {
  if (!(target instanceof HTMLElement)) return false;
  const field = target.closest(
    "input, textarea, select, [role='textbox'], [contenteditable]:not([contenteditable='false'])",
  );
  return field !== null && !field.matches(textless);
}

/** Open menus and dialogs keep their keys for themselves. */
function isInOverlay(target: EventTarget | null): boolean {
  return (
    target instanceof HTMLElement &&
    target.closest("[role='dialog'], [role='alertdialog'], [role='menu'], [role='listbox']") !==
      null
  );
}

interface Listener {
  id: ShortcutId;
  run: (event: KeyboardEvent) => void;
}

/** Where two listeners share a key, the one that came last answers, such as an open issue. */
const listeners: Listener[] = [];

/** How long the second key of "g b" may take. */
const patience = 1500;
let first: { keys: string; until: number } | null = null;

function onKeyDown(event: KeyboardEvent) {
  if (event.defaultPrevented || event.isComposing) return;
  const pressed = pressedKeys(event);
  // Shift and its like on their own do not end a sequence.
  if (!pressed) return;
  const started = first && event.timeStamp < first.until ? first.keys : null;
  first = null;

  const plain = !pressed.startsWith("mod+");
  if (plain && (isTyping(event.target) || isInOverlay(event.target))) return;

  const keys = started ? `${started} ${pressed}` : pressed;
  const enabled = listeners.filter(({ id }) => characterKeys.get() || !isCharacterKey(id));
  const match = enabled.findLast(({ id }) => shortcuts[id].keys === keys);
  if (match) {
    event.preventDefault();
    if (!event.repeat || shortcuts[match.id].repeat) match.run(event);
  } else if (!started && enabled.some(({ id }) => shortcuts[id].keys.startsWith(`${keys} `))) {
    first = { keys, until: event.timeStamp + patience };
  }
}

/**
 * Runs a handler for a shortcut of the catalog in lib/shortcuts. Keys without Cmd or Ctrl do
 * nothing while someone types, or inside a dialog or menu.
 */
export function useShortcut(
  id: ShortcutId,
  handler: (event: KeyboardEvent) => void,
  options: { enabled?: boolean } = {},
) {
  const { enabled = true } = options;
  const run = useEffectEvent(handler);

  useEffect(() => {
    if (!enabled) return;
    const listener: Listener = { id, run: (event) => run(event) };
    if (listeners.length === 0) window.addEventListener("keydown", onKeyDown);
    listeners.push(listener);
    return () => {
      listeners.splice(listeners.indexOf(listener), 1);
      if (listeners.length === 0) window.removeEventListener("keydown", onKeyDown);
    };
  }, [id, enabled]);
}
