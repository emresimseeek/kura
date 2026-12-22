import { useState } from "react";

/**
 * Keeps the value of an earlier render for as long as the new one is the same to the eye, so that
 * what is made from it does not render again. same has to be a function outside the component.
 */
export function useKept<T>(next: T, same: (kept: T, next: T) => boolean): T {
  const [kept, setKept] = useState(next);
  if (kept === next || same(kept, next)) return kept;
  setKept(next);
  return next;
}

/** Compares two lists entry by entry. Lists that are not there are the same as each other. */
export const sameList =
  <T>(same: (kept: T, next: T) => boolean) =>
  (kept: readonly T[] | undefined, next: readonly T[] | undefined): boolean => {
    if (!kept || !next) return kept === next;
    return (
      kept.length === next.length &&
      next.every((item, index) => item === kept[index] || same(kept[index] as T, item))
    );
  };
