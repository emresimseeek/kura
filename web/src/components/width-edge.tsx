import type { KeyboardEvent, PointerEvent } from "react";
import { cn } from "@/lib/utils";

interface WidthEdgeProps {
  /** Says what gets wider, for screen readers. */
  label: string;
  /** The width as it is drawn now. */
  width: number;
  min: number;
  max: number;
  /** Each step of a drag. */
  onDrag: (width: number) => void;
  /** The width that was chosen, once at the end of a drag and for each key. */
  onChange: (width: number) => void;
  /** Back to the usual width. */
  onReset: () => void;
  /** Which side of the line grows when dragged toward the other side. Defaults to "left". */
  side?: "left" | "right";
  /** Its place. The line itself is the one left of `left`. */
  className?: string;
  left: string | number;
}

/** The line between two parts beside each other. Dragging it gives the chosen side more or less room. */
export function WidthEdge({
  label,
  width,
  min,
  max,
  onDrag,
  onChange,
  onReset,
  side = "left",
  className,
  left,
}: WidthEdgeProps) {
  const within = (wanted: number) => Math.round(Math.min(max, Math.max(min, wanted)));
  const direction = side === "right" ? -1 : 1;

  const onPointerDown = (event: PointerEvent<HTMLElement>) => {
    if (event.button !== 0 || !event.isPrimary) return;
    const element = event.currentTarget;
    const start = event.clientX;
    let chosen = width;
    let moved = false;
    // The edge keeps the pointer, so nothing else on the page notices it until it is let go.
    element.setPointerCapture(event.pointerId);
    const move = (next: globalThis.PointerEvent) => {
      const wanted = within(width + (next.clientX - start) * direction);
      if (wanted === chosen) return;
      chosen = wanted;
      moved = true;
      onDrag(wanted);
    };
    element.addEventListener("pointermove", move);
    element.addEventListener(
      "lostpointercapture",
      () => {
        element.removeEventListener("pointermove", move);
        // A click alone chooses nothing.
        if (moved) onChange(chosen);
      },
      { once: true },
    );
  };

  const onKeyDown = (event: KeyboardEvent) => {
    if (event.altKey || event.ctrlKey || event.metaKey) return;
    const wanted = {
      ArrowLeft: width - 16 * direction,
      ArrowRight: width + 16 * direction,
      Home: min,
      End: max,
    }[event.key];
    if (wanted === undefined) return;
    event.preventDefault();
    onChange(within(wanted));
  };

  return (
    // biome-ignore lint/a11y/useSemanticElements: a rule cannot be dragged
    <div
      role="separator"
      aria-orientation="vertical"
      aria-label={label}
      aria-valuenow={width}
      aria-valuemin={min}
      aria-valuemax={max}
      tabIndex={0}
      onPointerDown={onPointerDown}
      // No text is selected on the way.
      onMouseDown={(event) => event.preventDefault()}
      onKeyDown={onKeyDown}
      onDoubleClick={onReset}
      className={cn(
        "absolute inset-y-0 w-2 -translate-x-1/2 cursor-col-resize touch-none select-none rounded-none outline-none after:absolute after:inset-y-0 after:left-1/2 after:w-0.5 after:-translate-x-1/2 hover:after:bg-foreground/30 focus-visible:ring-0 focus-visible:after:bg-ring active:after:bg-foreground/50",
        className,
      )}
      style={{ left }}
    />
  );
}
