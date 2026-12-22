import { persisted } from "@/lib/persisted";
import { getLook } from "@/lib/theme";
import type { Row } from "./rows";

// The measures of the timeline in pixels.

export const headHeight = 48;
/** The line of sprints and releases below the days. */
export const plansHeight = 32;
export const rowHeight = 32;
export const introHeight = 168;
export const barHeight = 22;
/** So narrow a bar can still be seen and taken. */
export const narrowestBar = 10;

export const heightOf = (row: Row) => (row.kind === "intro" ? introHeight : rowHeight);

/** Only the first row can have another height. */
export const topOf = (rows: Row[], index: number) =>
  index * rowHeight + (index > 0 && rows[0]?.kind === "intro" ? introHeight - rowHeight : 0);

/** The lane of the names, and that of the days beside it. */
export const nameCellClass =
  "flex w-(--names) shrink-0 items-center gap-2 border-b pr-3 pl-(--gutter)";
export const laneClass = "relative flex min-w-0 flex-1 border-border/60 border-b";

export const namesLimits = { min: 240, max: 760, standard: 520 };
export const namesStore = persisted<number>("timeline-table", namesLimits.standard);

/** The width of the names in a box: as chosen, but at most half of it, and less on a phone. */
export function namesWidth(chosen: number, box: number): number {
  if (box < 576) return Math.round(box * 0.4);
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

/** How wide the title of a bar is, without asking the page to lay it out. */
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
