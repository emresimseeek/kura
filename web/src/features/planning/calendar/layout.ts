import { persisted } from "@/lib/persisted";

// What decides on the form of the calendar, also before the calendar itself is loaded.

/** "month" or "week", or "" as long as nobody has chosen. */
export const storedView = persisted<string>("calendar-view", "");
export const storedSide = persisted("calendar-side", true);
/** Whether the weeks last had a row for every person. */
export const weekHasPeople = persisted("calendar-people", false);

/** The widths of the content area from which there is a grid, and room for a column beside it. */
export const gridWidth = 576;
export const sideWidth = 896;

/** The days end on the edge of the bar above, or at the list beside them. */
export const calendarEnd = (side: boolean) =>
  side ? "[--end:0px]" : "[--end:calc(var(--gutter)-1px)]";
export const calendarSideClass = "flex w-80 shrink-0 flex-col px-(--gutter) pb-4";
/** One track for the names or, without them, for the room at the edge. */
export const weekColumns = (people: boolean) =>
  `grid pr-(--end) ${
    people ? "grid-cols-[13rem_minmax(0,1fr)]" : "grid-cols-[calc(var(--gutter)-1px)_minmax(0,1fr)]"
  }`;
