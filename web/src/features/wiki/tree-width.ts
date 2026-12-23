import { persisted } from "@/lib/persisted";

// The width of the list of pages beside a page, in pixels.

export const treeLimits = { min: 208, max: 640, page: 416 };

/** What was chosen in this browser. Null is the usual width. */
export const treeStore = persisted<number | null>("wiki-tree", null);

/** The most the list can have in the room it shares with the page, which keeps enough to read. */
export const widestTree = (room: number) =>
  Math.max(treeLimits.min, Math.min(treeLimits.max, Math.floor(room - treeLimits.page)));

/**
 * The same limits for the browser, so that the list gives way by itself when the window or the
 * sidebar takes room, and is as wide as chosen again after that.
 */
export function treeWidth(chosen: number | null): string {
  const wanted = Number.isFinite(chosen) ? `${chosen}px` : "calc(14rem + 2 * var(--gutter))";
  return `clamp(${treeLimits.min}px, ${wanted}, min(${treeLimits.max}px, 100% - ${treeLimits.page}px))`;
}
