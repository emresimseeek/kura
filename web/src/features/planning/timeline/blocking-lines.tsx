import { cn } from "@/lib/utils";
import { rowHeight } from "./layout";

interface Point {
  x: number;
  y: number;
}

export interface BlockingLine {
  id: string;
  from: Point;
  to: Point;
  /** The blocked issue begins before the other one ends. */
  clash: boolean;
  strong: boolean;
}

/** How far a line goes on beside a bar before it bends, and how round the bends are. */
const beside = 10;
const round = 5;

/** From the end of one bar to the start of another, only along the scale and the rows. */
export function linePath(from: Point, to: Point): string {
  const down = to.y > from.y ? 1 : -1;
  const out = from.x + beside;
  const into = to.x - beside;
  const start = `M${from.x} ${from.y}H${out - round}q${round} 0 ${round} ${round * down}`;
  if (into >= out) {
    return `${start}V${to.y - round * down}q0 ${round * down} ${round} ${round * down}H${to.x}`;
  }
  // The other bar begins further left, so the line goes back between two rows.
  const between = to.y - Math.round(rowHeight / 2) * down;
  return [
    start,
    `V${between - round * down}q0 ${round * down} ${-round} ${round * down}`,
    `H${into + round}q${-round} 0 ${-round} ${round * down}`,
    `V${to.y - round * down}q0 ${round * down} ${round} ${round * down}H${to.x}`,
  ].join("");
}

/** Which bar has to end before which other one can begin. */
export function BlockingLines({ lines }: { lines: BlockingLine[] }) {
  if (lines.length === 0) return null;
  return (
    <svg
      aria-hidden="true"
      className="pointer-events-none absolute top-0 left-(--names) z-[1] size-px overflow-visible fill-none"
    >
      {lines.map(({ id, from, to, clash, strong }) => (
        <g
          key={id}
          className={cn(
            clash ? "stroke-(--tag-red)" : "stroke-muted-foreground",
            !strong && "opacity-60",
          )}
          strokeWidth={strong ? 1.5 : 1}
          strokeLinecap="round"
          strokeLinejoin="round"
        >
          <path d={linePath(from, { x: to.x - 1, y: to.y })} />
          <path d={`M${to.x - 5} ${to.y - 3.5}L${to.x - 1} ${to.y}L${to.x - 5} ${to.y + 3.5}`} />
        </g>
      ))}
    </svg>
  );
}
