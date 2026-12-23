import { persisted } from "@/lib/persisted";
import { getLook } from "@/lib/theme";
import type { TimeScale } from "./scale";

// The measures of the timeline in pixels.

/** A finger needs more room than a mouse. */
const coarse = window.matchMedia("(pointer: coarse)").matches;

/** The two lines of the scale. */
export const headHeight = 52;
/** The line of sprints and releases below the days. */
export const plansHeight = 32;
export const epicHeight = coarse ? 44 : 36;
export const rowHeight = coarse ? 44 : 32;
export const introHeight = 168;
/** Above and below the bars and numbers of a row, whose last pixel is its line. */
export const barInset = coarse ? 8 : 4;
/** So narrow a bar can still be seen and taken. */
export const narrowestBar = 10;
/** Today is wider than the other days, for what runs and waits now. */
export const todayWidth = (box: number) => (box < 576 ? 112 : 164);

/** Where a bar or a number stands between the lines of two days: 2 px away from both. */
export function barPlace({ placeOf }: Pick<TimeScale, "placeOf">, first: number, end: number) {
  const left = placeOf(first) + 3;
  return { left, right: Math.max(placeOf(end) - 2, left + narrowestBar) };
}

/** The lane of the names, and that of the days beside it. Its line at the right counts as padding. */
export const nameCellClass =
  "flex w-(--names) shrink-0 items-center gap-2 border-r border-b pr-[11px] pl-(--gutter)";
/** The ground of an epic and of other headings. It hides the lines of the days. */
export const headingGround = "bg-[color-mix(in_oklab,var(--muted)_45%,var(--background))]";
export const laneClass = "relative flex min-w-0 flex-1 border-border/60 border-b";

export const namesLimits = { min: 240, max: 760, standard: 440 };
export const namesStore = persisted<number>("timeline-table", namesLimits.standard);

/** The width of the names in a box: as chosen, but at most half of it, and less on a phone. */
export function namesWidth(chosen: number, box: number): number {
  if (box < 576) return Math.round(box * 0.44);
  const wanted = Number.isFinite(chosen) ? chosen : namesLimits.standard;
  return Math.round(
    Math.min(Math.max(wanted, namesLimits.min), namesLimits.max, Math.floor(box / 2)),
  );
}

let context: CanvasRenderingContext2D | null | undefined;
const widths = new Map<string, number>();
/** The font of the page, as in getLook, and how a canvas has to be told. */
let measured = "";
let font = "";

/** How wide a short text of 12 px is, without asking the page to lay it out. */
export function titleWidth(text: string): number {
  const { font: chosen } = getLook();
  if (chosen !== measured) {
    measured = chosen;
    widths.clear();
    font = `500 12px ${getComputedStyle(document.body).fontFamily}`;
  }
  const known = widths.get(text);
  if (known !== undefined) return known;
  context ??= document.createElement("canvas").getContext("2d");
  if (!context) return text.length * 6.5;
  context.font = font;
  const width = context.measureText(text).width;
  // The others in the list are only seen as long as the first one is not there.
  if (document.fonts?.check(font.split(",")[0] ?? font, text)) widths.set(text, width);
  return width;
}
