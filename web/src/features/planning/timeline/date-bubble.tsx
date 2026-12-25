import { t } from "@/i18n";
import { cn } from "@/lib/utils";
import { rowHeight } from "./layout";
import { type Span, spanText } from "./scale";

/** Half of the widest text, so that the bubble is not cut at the sides. */
const half = 84;

/** The dates of the bar under the pointer, and where it would be dropped. */
export function DateBubble({
  span,
  today,
  end,
  waits,
  left,
  right,
  view,
  top,
  below,
}: {
  span: Span;
  today: number;
  /** The end that is dragged. The bubble stands there. */
  end: "start" | "end" | null;
  /** It comes only when the pointer rests. */
  waits: boolean;
  left: number;
  right: number;
  /** The first and last pixel that is in view. */
  view: readonly [number, number];
  /** Of the row. */
  top: number;
  below: boolean;
}) {
  const seenLeft = Math.max(left, view[0]);
  const seenRight = Math.min(right, view[1]);
  if (seenRight < view[0] || seenLeft > view[1]) return null;
  const middle = end === "start" ? left : end === "end" ? right : (seenLeft + seenRight) / 2;
  const x = Math.min(Math.max(middle, view[0] + half), view[1] - half);
  return (
    <span
      aria-hidden="true"
      className={cn(
        "pointer-events-none absolute left-(--names) z-[8] flex h-6 items-center gap-1.5 whitespace-nowrap rounded-md bg-foreground px-2 text-background text-xs tabular-nums",
        waits &&
          "fade-in-0 animate-in fill-mode-backwards delay-400 duration-(--motion-fast) ease-(--motion-ease)",
      )}
      style={{ top: below ? top + rowHeight - 2 : top - 22, translate: `calc(${x}px - 50%)` }}
    >
      {spanText(span, today)}
      <span className="opacity-70">
        {t("planning.timeline.days", { count: span[1] - span[0] + 1 })}
      </span>
    </span>
  );
}
