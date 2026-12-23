import { persisted } from "@/lib/persisted";

// What decides on the form of the calendar, also before the calendar itself is loaded.

/** "month" or "week", or "" as long as nobody has chosen. */
export const storedView = persisted<string>("calendar-view", "");
/** The list of issues without a date beside the days. */
export const storedSide = persisted("calendar-side", false);

/** The widths of the content area from which the lines have columns, and room for a list beside it. */
export const gridWidth = 576;
export const sideWidth = 896;

export const coarse = window.matchMedia("(pointer: coarse)").matches;

/** The month ends on the edge of the bar above, or at the list beside it. */
export const calendarEnd = (side: boolean) =>
  side ? "[--end:0px]" : "[--end:calc(var(--gutter)-1px)]";
export const calendarSideClass = "flex w-80 shrink-0 flex-col px-(--gutter) pb-4";

/** The heights of a day and of what is in it. A finger needs more. */
export const lineHeights = (narrow: boolean) => ({
  day: narrow ? 48 : coarse ? 44 : 40,
  row: narrow || coarse ? 44 : 32,
});

/*
 * The columns of the lines, by the width of the area that scrolls. The numbers of a day and the time
 * of an issue end on the same edge, and the text of a day begins where the titles do.
 */

export const dayLineClass =
  "relative flex h-full min-w-0 items-center border-b px-(--gutter) @xl:grid @xl:grid-cols-[1.5rem_6.5rem_minmax(0,1fr)_auto] @4xl:grid-cols-[1.5rem_6.5rem_minmax(0,1fr)_6rem_repeat(4,5rem)]";
export const chevronClass = "size-4 shrink-0 text-muted-foreground @max-xl:order-last";
/** Narrow, the numbers stand beside each other. Wide, each has a column. */
export const numbersClass =
  "ml-auto flex shrink-0 items-center gap-3 pl-3 @max-xl:mr-2 @4xl:contents text-xs tabular-nums whitespace-nowrap";

const issueLine = "relative h-full min-w-0 items-center border-border/60 border-b px-(--gutter)";
export const issueLineClass = `${issueLine} flex gap-2 @xl:grid @xl:grid-cols-[1.5rem_1.5rem_5rem_minmax(0,1fr)_2rem_8.5rem] @xl:gap-0 @4xl:grid-cols-[1.5rem_1.5rem_5rem_minmax(0,1fr)_8.75rem_11rem]`;
/** A line below a day that is no issue. */
export const plainLineClass = `${issueLine} flex gap-2 text-muted-foreground @xl:pl-[calc(var(--gutter)+1.5rem)]`;
