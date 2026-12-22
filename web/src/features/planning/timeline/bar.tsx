import type { CSSProperties, KeyboardEvent, PointerEvent } from "react";
import type { Issue, Status } from "@/api/types";
import { openIssue } from "@/features/issues";
import { t } from "@/i18n";
import { colorValue } from "@/lib/colors";
import { cn } from "@/lib/utils";
import type { Mode } from "../timeline-model";
import { barHeight, narrowestBar, rowHeight, titleWidth } from "./layout";

import type { Span } from "./scale";

export interface BarProps {
  issue: Issue;
  status: Status | undefined;
  span: Span;
  /** In words, for screen readers. */
  dates: string;
  /** Pixels from the first day of the timeline. */
  left: number;
  width: number;
  /** An epic: a bracket over the issues below it. */
  bracket: boolean;
  /** Its dates can be changed here. */
  movable: boolean;
  /** It is open and its last day has passed. */
  late: boolean;
  dragged: boolean;
  /** It is out of view, so what stands beside it goes too. */
  hidden: boolean;
  /** There is no room for the title beside it. */
  tight: boolean;
  /** A line to a blocked issue begins at its end. */
  blocks: boolean;
  /** The text that explains the keys. */
  keysId: string;
  onGrab: (mode: Mode, event: PointerEvent) => void;
  onShift: (mode: Mode, by: number) => void;
}

const tint = (percent: number) => `color-mix(in oklab, var(--tone) ${percent}%, var(--background))`;

/** The bar that a finger takes near one of its ends is resized, unless it is too short for that. */
const fingerEnd = 20;

export function Bar(props: BarProps) {
  const {
    issue,
    status,
    dates,
    left,
    bracket,
    movable,
    late,
    dragged,
    hidden,
    tight,
    blocks,
    keysId,
  } = props;
  const { onGrab, onShift } = props;
  const width = Math.max(props.width, narrowestBar);
  const done = issue.child_count > 0 ? (issue.child_done_count / issue.child_count) * 100 : 0;
  const Shape = bracket ? Bracket : Block;

  const onPointerDown = (event: PointerEvent) => {
    if (event.pointerType !== "touch") return onGrab("move", event);
    const box = event.currentTarget.getBoundingClientRect();
    const long = box.width > fingerEnd * 3;
    if (long && event.clientX < box.left + fingerEnd) onGrab("start", event);
    else if (long && event.clientX > box.right - fingerEnd) onGrab("end", event);
    else onGrab("move", event);
  };
  const onKeyDown = (event: KeyboardEvent) => {
    const by = event.key === "ArrowLeft" ? -1 : event.key === "ArrowRight" ? 1 : 0;
    if (!by || !event.shiftKey) return;
    event.preventDefault();
    onShift(event.altKey ? "end" : event.ctrlKey ? "start" : "move", by);
  };

  return (
    <button
      type="button"
      data-part="bar"
      onPointerDown={movable ? onPointerDown : undefined}
      onKeyDown={movable ? onKeyDown : undefined}
      onClick={() => openIssue(issue.key)}
      aria-label={t("planning.timeline.bar", { key: issue.key, title: issue.title, dates })}
      aria-describedby={movable ? keysId : undefined}
      className={cn(
        "group/bar absolute z-[2] select-none rounded-md text-left text-xs outline-none [-webkit-touch-callout:none] focus-visible:ring-2 focus-visible:ring-ring",
        movable && "cursor-grab",
        dragged && "z-[3] cursor-grabbing",
      )}
      style={
        {
          left,
          width,
          top: (rowHeight - barHeight) / 2,
          height: barHeight,
          "--tone": colorValue(status?.color ?? "gray"),
        } as CSSProperties
      }
    >
      <Shape {...{ width, done, late, dragged, hidden, tight, blocks }} title={issue.title} />
      {movable && (
        <>
          <Handle side="start" outside={width < 28} dragged={dragged} onGrab={onGrab} />
          <Handle side="end" outside={width < 28} dragged={dragged} onGrab={onGrab} />
        </>
      )}
    </button>
  );
}

interface ShapeProps {
  title: string;
  width: number;
  /** How much of what is below it is done, in percent. */
  done: number;
  late: boolean;
  dragged: boolean;
  hidden: boolean;
  tight: boolean;
  blocks: boolean;
}

/** The title stays in view while a long bar goes out of it on the left. */
const titleClass = "sticky left-[calc(var(--names)+0.5rem)] block w-fit font-medium leading-4";

function Block(props: ShapeProps) {
  const { title, width, done, late, dragged, hidden, tight, blocks } = props;
  const inside = titleWidth(title) + 18 <= width || width >= (tight ? 56 : 280);
  return (
    <>
      <span
        className={cn(
          "absolute inset-0 overflow-clip rounded-md border transition-shadow",
          dragged && "shadow-md",
        )}
        style={{ backgroundColor: tint(14), borderColor: tint(45) }}
      >
        {done > 0 && (
          <span
            className="absolute inset-y-0 left-0"
            style={{ width: `${done}%`, backgroundColor: tint(28) }}
          />
        )}
        {late && <span className="absolute inset-y-0 right-0 w-[3px] bg-(--tag-red)" />}
      </span>
      {inside ? (
        <span className="absolute inset-0 overflow-clip rounded-md px-2 py-1.5">
          <span className={cn(titleClass, "max-w-full truncate")}>{title}</span>
        </span>
      ) : (
        !hidden && (
          <span
            className={cn(
              "absolute top-1.5 left-full max-w-80 truncate font-medium leading-4",
              blocks ? "ml-5" : "ml-2",
            )}
          >
            {title}
          </span>
        )
      )}
    </>
  );
}

/** A thin line with both ends bent down, and its title above. */
function Bracket({ title, done, late, hidden }: ShapeProps) {
  return (
    <>
      {!hidden && (
        <span className="absolute inset-x-0 -top-0.5 whitespace-nowrap">
          <span className={titleClass}>{title}</span>
        </span>
      )}
      <span
        className="absolute inset-x-0 bottom-0 h-2.5 overflow-clip rounded-t-[3px] [clip-path:polygon(0_0,100%_0,100%_100%,calc(100%-3px)_100%,calc(100%-3px)_5px,3px_5px,3px_100%,0_100%)]"
        style={{ backgroundColor: tint(45) }}
      >
        <span
          className="absolute inset-y-0 left-0"
          style={{ width: `${done}%`, backgroundColor: "var(--tone)" }}
        />
        {late && <span className="absolute inset-y-0 right-0 w-[3px] bg-(--tag-red)" />}
      </span>
    </>
  );
}

function Handle({
  side,
  outside,
  dragged,
  onGrab,
}: {
  side: "start" | "end";
  /** A bar too short to hold it has it beside. */
  outside: boolean;
  dragged: boolean;
  onGrab: BarProps["onGrab"];
}) {
  return (
    <span
      onPointerDown={(event) => {
        event.stopPropagation();
        onGrab(side, event);
      }}
      className={cn(
        "absolute inset-y-0 flex w-2.5 cursor-ew-resize items-center justify-center pointer-coarse:hidden",
        side === "start" ? (outside ? "right-full" : "left-0") : outside ? "left-full" : "right-0",
      )}
    >
      <span
        className={cn(
          "h-3 w-0.5 rounded-full bg-(--tone) opacity-0 transition-opacity group-hover/bar:opacity-100",
          dragged && "opacity-100",
        )}
      />
    </span>
  );
}
