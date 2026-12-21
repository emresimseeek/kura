import { useSyncExternalStore } from "react";

// Unsaved text, kept in the browser until it is saved, dropped or the person signs out. The names
// hold the account ID, see hooks/use-draft.ts, so another account never sees it.

const prefix = "kura.draft.";
const writeDelay = 300;

const values = new Map<string, unknown>();
const unwritten = new Set<string>();
const listeners = new Set<() => void>();
let timer: ReturnType<typeof setTimeout> | undefined;

function writeAll() {
  clearTimeout(timer);
  timer = undefined;
  for (const name of unwritten) {
    const value = values.get(name);
    try {
      if (value === null) localStorage.removeItem(prefix + name);
      else localStorage.setItem(prefix + name, JSON.stringify(value));
      unwritten.delete(name);
    } catch {
      // Storage is blocked or full. The text still holds until the page is closed.
    }
  }
}

// Typing is written after a short pause, so leaving the page writes what is still waiting.
window.addEventListener("pagehide", writeAll);
document.addEventListener("visibilitychange", writeAll);
window.addEventListener("beforeunload", (event) => {
  writeAll();
  // Text the browser could not keep would be lost.
  if (unwritten.size > 0) event.preventDefault();
});

export function readDraft<T>(name: string): T | null {
  if (!values.has(name)) {
    let value: unknown = null;
    try {
      value = JSON.parse(localStorage.getItem(prefix + name) ?? "null");
    } catch {
      // Storage is blocked, or something else wrote there.
    }
    values.set(name, value);
  }
  return values.get(name) as T | null;
}

/** null drops the draft. */
export function writeDraft<T>(name: string, value: T | null) {
  values.set(name, value);
  unwritten.add(name);
  if (value === null) writeAll();
  else timer ??= setTimeout(writeAll, writeDelay);
  for (const listener of listeners) listener();
}

/** For signing out. */
export function clearDrafts() {
  values.clear();
  unwritten.clear();
  try {
    for (const key of Object.keys(localStorage)) {
      if (key.startsWith(prefix)) localStorage.removeItem(key);
    }
  } catch {
    // Storage is blocked, so nothing was kept.
  }
  for (const listener of listeners) listener();
}

function subscribe(listener: () => void) {
  listeners.add(listener);
  return () => listeners.delete(listener);
}

/** The draft, the same for every component that uses the name. */
export function useDraftValue<T>(name: string): T | null {
  return useSyncExternalStore(subscribe, () => readDraft<T>(name));
}
