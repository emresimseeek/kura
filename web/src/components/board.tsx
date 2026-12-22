import type { ReactNode } from "react";
import type { Status } from "@/api/types";
import { formatNumber } from "@/lib/format";
import { cn } from "@/lib/utils";
import { StatusIcon } from "./issue-icons";

/** Equal columns that fill the area together, and scroll sideways where a card would be too narrow. */
export const boardColumns = (count: number) => ({
  gridTemplateColumns: `repeat(${count}, minmax(17rem, 1fr))`,
});

/**
 * Around columns that end together, one gutter from every edge. They take the height of the
 * area, not what a scroll bar leaves of it, so that the bar lies in the free room below them.
 */
export const boardClass =
  "grid h-[var(--area-height,100cqh)] min-w-min grid-rows-[minmax(0,1fr)] gap-2 p-(--gutter)";

/** The surface of a column or, with lanes, of a cell. */
export const columnClass = "min-h-0 min-w-0 rounded-lg bg-muted/50";

/**
 * The free room at both sides of a column: 8 px, or more where a scroll bar takes room and has to
 * fit into it. --scrollbar is its width.
 */
export const columnSides = "px-[max(0.5rem,calc(var(--scrollbar,0px)+1px))]";

/** The room around the cards of a column. The upper 4 px lie below the end of its heading. */
export const cardsClass = `${columnSides} pt-1`;

/** The columns of a lane. A scroll bar of the area takes its room from the free room beside them. */
export const laneClass = "grid gap-2 pr-[calc(var(--gutter)-var(--scrollbar,0px))] pl-(--gutter)";

/** The headings above all lanes. */
export const laneHeadClass = `${laneClass} pt-(--gutter) pb-4`;

/** The heading of a column, which stays while its cards scroll. */
export function ColumnHeading({
  status,
  count,
  className,
  children,
}: {
  status: Pick<Status, "name" | "category" | "color">;
  /** Left out while it is not known. */
  count?: number;
  className?: string;
  /** At the end of the line. */
  children?: ReactNode;
}) {
  return (
    <div className={cn("flex h-9 min-w-0 shrink-0 items-center gap-2", columnSides, className)}>
      <StatusIcon status={status} decorative />
      <h2 className="truncate font-medium">{status.name}</h2>
      {count !== undefined && (
        <span className="text-muted-foreground text-xs tabular-nums">{formatNumber(count)}</span>
      )}
      {children}
    </div>
  );
}
