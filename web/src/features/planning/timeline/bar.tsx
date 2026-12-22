import type { KeyboardEvent, PointerEvent } from "react";
import type { Issue, Person, Status } from "@/api/types";
import { UserAvatar } from "@/components/user-avatar";
import { openIssue } from "@/features/issues";
import { t } from "@/i18n";
import { cn } from "@/lib/utils";
import { avatarOnStatus, statusSurface, statusTint } from "../status-surface";
import type { Mode } from "../timeline-model";
import { barHeight, narrowestBar, rowHeight } from "./layout";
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
  /** How long it is. */
  days: number;
  /** Who does it. */
  person: Person | undefined;
  /** Its dates can be changed here. */
  movable: boolean;
  /** It is open and its last day has passed. */
  late: boolean;
  dragged: boolean;
  /** The text that explains the keys. */
  keysId: string;
  onGrab: (mode: Mode, event: PointerEvent) => void;
  onShift: (mode: Mode, by: number) => void;
}

/** The bar that a finger takes near one of its ends is resized, unless it is too short for that. */
const fingerEnd = 20;

export function Bar(props: BarProps) {
  const { issue, status, dates, left, days, person, movable, late, dragged, keysId } = props;
  const { onGrab, onShift } = props;
  const width = Math.max(props.width, narrowestBar);
  const done = issue.child_count > 0 ? (issue.child_done_count / issue.child_count) * 100 : 0;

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
        // With the focus it comes out from behind the names, which are always in view themselves.
        "group/bar absolute z-[2] scroll-ml-[calc(var(--names)+1rem)] select-none rounded-md text-left text-xs outline-none [-webkit-touch-callout:none] focus-visible:ring-2 focus-visible:ring-ring",
        movable && "cursor-grab",
        dragged && "z-[3] cursor-grabbing",
      )}
      style={{
        left,
        width,
        top: (rowHeight - barHeight) / 2,
        height: barHeight,
        ...statusTint(status),
      }}
    >
      <span
        className={cn(
          statusSurface(issue),
          "absolute inset-0 overflow-clip rounded-[5px] border border-[color-mix(in_oklab,var(--tone)_50%,var(--background))] transition-shadow",
          dragged && "shadow-md",
        )}
      >
        {done > 0 && (
          <span
            className="absolute inset-y-0 left-0 bg-[color-mix(in_oklab,var(--tint)_35%,transparent)]"
            style={{ width: `${done}%` }}
          />
        )}
        {late && <span className="absolute inset-y-0 right-0 w-1 bg-(--tag-red)" />}
        <span className="sticky left-(--names) flex h-full w-fit max-w-full items-center gap-1.5 pr-1.5 pl-0.5">
          {person && width >= 24 && (
            <UserAvatar user={person} size="xs" decorative className={avatarOnStatus} />
          )}
          {width >= 84 && (
            <span className="truncate tabular-nums first:pl-1.5">
              {t("planning.timeline.days", { count: days })}
            </span>
          )}
        </span>
      </span>
      {movable && (
        <>
          <Handle side="start" outside={width < 28} dragged={dragged} onGrab={onGrab} />
          <Handle side="end" outside={width < 28} dragged={dragged} onGrab={onGrab} />
        </>
      )}
    </button>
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
          "h-3 w-0.5 rounded-full bg-foreground/50 opacity-0 transition-opacity group-hover/bar:opacity-100",
          dragged && "opacity-100",
        )}
      />
    </span>
  );
}
