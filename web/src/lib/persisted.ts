import { useSyncExternalStore } from "react";

/** A value kept in localStorage that every component using it follows. */
export interface Persisted<T> {
  get: () => T;
  set: (next: T) => void;
  remove: () => void;
  /** Tells those who use it that another tab changed it. */
  changed: () => void;
  use: () => T;
}

export function persisted<T>(name: string, fallback: T): Persisted<T> {
  const key = `kura.${name}`;
  const listeners = new Set<() => void>();
  let cached: { raw: string | null; value: T } | undefined;

  const readRaw = () => {
    try {
      return localStorage.getItem(key);
    } catch {
      return cached?.raw ?? null;
    }
  };
  const parse = (raw: string | null): T => {
    if (raw === null) return fallback;
    try {
      // Plain text is stored without quotes, so that public/theme.js can read it.
      return typeof fallback === "string" ? (raw as T) : (JSON.parse(raw) as T);
    } catch {
      return fallback;
    }
  };
  const get = () => {
    const raw = readRaw();
    if (!cached || cached.raw !== raw) cached = { raw, value: parse(raw) };
    return cached.value;
  };
  const changed = () => {
    for (const listener of listeners) listener();
  };
  const set = (next: T) => {
    const raw = typeof next === "string" ? next : JSON.stringify(next);
    cached = { raw, value: next };
    try {
      localStorage.setItem(key, raw);
    } catch {
      // Storage is blocked or full. The value still holds until the page is closed.
    }
    changed();
  };
  const remove = () => {
    cached = undefined;
    try {
      localStorage.removeItem(key);
    } catch {
      // Storage is blocked, so there is nothing to remove.
    }
    changed();
  };
  const subscribe = (listener: () => void) => {
    listeners.add(listener);
    return () => listeners.delete(listener);
  };
  return { get, set, remove, changed, use: () => useSyncExternalStore(subscribe, get) };
}
