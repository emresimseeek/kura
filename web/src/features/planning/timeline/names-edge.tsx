import type { KeyboardEvent, PointerEvent } from "react";
import { t } from "@/i18n";
import { namesLimits, namesStore } from "./layout";

/** The edge between the names and the days. Dragging it gives the titles more or less room. */
export function NamesEdge({ width }: { width: number }) {
  const onPointerDown = (event: PointerEvent<HTMLElement>) => {
    if (event.button !== 0) return;
    const element = event.currentTarget;
    const start = event.clientX;
    element.setPointerCapture(event.pointerId);
    const move = (next: globalThis.PointerEvent) =>
      namesStore.set(
        Math.min(namesLimits.max, Math.max(namesLimits.min, width + next.clientX - start)),
      );
    element.addEventListener("pointermove", move);
    element.addEventListener(
      "lostpointercapture",
      () => element.removeEventListener("pointermove", move),
      { once: true },
    );
  };
  const onKeyDown = (event: KeyboardEvent) => {
    const by = event.key === "ArrowLeft" ? -16 : event.key === "ArrowRight" ? 16 : 0;
    if (!by) return;
    event.preventDefault();
    namesStore.set(Math.min(namesLimits.max, Math.max(namesLimits.min, width + by)));
  };
  return (
    // biome-ignore lint/a11y/useSemanticElements: a rule cannot be dragged
    <div
      role="separator"
      aria-orientation="vertical"
      aria-label={t("planning.timeline.names")}
      aria-valuenow={width}
      aria-valuemin={namesLimits.min}
      aria-valuemax={namesLimits.max}
      tabIndex={0}
      onPointerDown={onPointerDown}
      onKeyDown={onKeyDown}
      onDoubleClick={() => namesStore.set(namesLimits.standard)}
      className="absolute inset-y-0 z-30 w-2 -translate-x-1/2 cursor-col-resize rounded-none outline-none after:absolute after:inset-y-0 after:left-1/2 after:w-0.5 after:-translate-x-1/2 hover:after:bg-foreground/30 focus-visible:ring-0 focus-visible:after:bg-ring active:after:bg-foreground/50 @max-xl:hidden pointer-coarse:hidden"
      style={{ left: width }}
    />
  );
}
