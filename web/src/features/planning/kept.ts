import { type RefObject, useLayoutEffect, useState } from "react";

/** How screens were left. Who comes back finds them so, until the page is closed. */
const kept = new Map<string, unknown>();

/** State that is still there on the way back to a screen. */
export function useKeptState<T>(name: string, first: T): [value: T, set: (value: T) => void] {
  const [value, setValue] = useState(() => (kept.has(name) ? (kept.get(name) as T) : first));
  const set = (next: T) => {
    kept.set(name, next);
    setValue(next);
  };
  return [value, set];
}

/** Brings an area back to where it was scrolled to, as soon as it has its content. */
export function useKeptScroll(name: string, area: RefObject<HTMLElement | null>, ready: boolean) {
  useLayoutEffect(() => {
    const box = area.current;
    if (!ready || !box) return;
    box.scrollTop = (kept.get(name) as number | undefined) ?? 0;
    return () => void kept.set(name, box.scrollTop);
  }, [name, area, ready]);
}
