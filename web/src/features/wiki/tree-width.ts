import { persisted } from "@/lib/persisted";

// The width of the list of pages beside a page, in pixels.

export const treeLimits = { min: 208, max: 640, page: 416 };

/** What was chosen in this browser. Null is the usual width. */
export const treeStore = persisted<number | null>("wiki-tree", null);

/** The most the list can have in the room it shares with the page, which keeps enough to read. */
export const widestTree = (room: number) =>
  Math.max(treeLimits.min, Math.min(treeLimits.max, Math.floor(room - treeLimits.page)));

/**
 * From 288 px in a window of 1440 it grows to 368 in one of 2560 and at most 24rem, so that names
 * can be told apart. It asks for the window, because the sidebar must not move it.
 */
const usual = "min(14rem + 2 * var(--gutter) + max(0px, (100vw - 90rem) / 14), 24rem)";

/**
 * The same limits for the browser, so that the list gives way by itself when the window or the
 * sidebar takes room, and is as wide as chosen again after that.
 */
export function treeWidth(chosen: number | null): string {
  const wanted = Number.isFinite(chosen) ? `${chosen}px` : usual;
  return `clamp(${treeLimits.min}px, ${wanted}, min(${treeLimits.max}px, 100% - ${treeLimits.page}px))`;
}
