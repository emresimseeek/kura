import type { PointerEvent } from "react";
import type { Person, Status } from "@/api/types";
import { useMinute } from "@/components/relative-time";
import { UserAvatar } from "@/components/user-avatar";
import { openIssue } from "@/features/issues";
import { formatElapsed } from "@/features/issues/duration";
import { t } from "@/i18n";
import { cn } from "@/lib/utils";
import { avatarOnStatus, statusSurface } from "../status-surface";
import type { Mode } from "../timeline-model";
import type { Work } from "../work";
import { WorkTime, waitName, workTint } from "../work-parts";
import { barInset, titleWidth } from "./layout";

interface BarPlace {
  /** Pixels from the first day of the timeline. */
  left: number;
  width: number;
  /** Too little of it is left in view for its text. */
  cut: boolean;
}

export interface BarProps extends BarPlace {
  work: Work;
  status: Status | undefined;
  /** In words, for screen readers. */
  dates: string;
  /** How long it is. */
  days: number;
  /** Its dates can be changed here. */
  movable: boolean;
  dragged: boolean;
  /** The text that explains the keys. */
  keysId: string;
  onGrab: (mode: Mode, event: PointerEvent) => void;
}

/** With the focus a bar comes out from behind the names, which are always in view themselves. */
const barClass =
  "absolute z-[2] scroll-ml-[calc(var(--names)+1rem)] select-none rounded-md text-left text-xs outline-none [-webkit-touch-callout:none] focus-visible:ring-2 focus-visible:ring-ring";
const surfaceClass =
  "absolute inset-0 overflow-clip rounded-[5px] border border-[color-mix(in_oklab,var(--tone)_50%,var(--background))]";
/** What a bar says stays in view while its beginning is not, 12 px beside the names. */
const textClass =
  "sticky left-[calc(var(--names)+0.375rem)] flex h-full w-fit max-w-full items-center";

/** A bar with less in view than this says nothing. A piece of a word would be left. */
export const textRoom = 84;

const inset = { top: barInset, bottom: barInset };

/** The bar that a finger takes near one of its ends is resized, unless it is too short for that. */
const fingerEnd = 20;

/** The dates of an issue. Its ends can be pulled. */
export function Bar({
  work,
  status,
  dates,
  left,
  width,
  cut,
  days,
  movable,
  dragged,
  keysId,
  onGrab,
}: BarProps) {
  const { issue } = work;
  const done = issue.child_count > 0 ? (issue.child_done_count / issue.child_count) * 100 : 0;

  const onPointerDown = (event: PointerEvent) => {
    if (event.pointerType !== "touch") return onGrab("move", event);
    const box = event.currentTarget.getBoundingClientRect();
    const long = box.width > fingerEnd * 3;
    if (long && event.clientX < box.left + fingerEnd) onGrab("start", event);
    else if (long && event.clientX > box.right - fingerEnd) onGrab("end", event);
    else onGrab("move", event);
  };

  return (
    <button
      type="button"
      data-part="bar"
      onPointerDown={movable ? onPointerDown : undefined}
      onClick={() => openIssue(issue.key)}
      aria-label={t("planning.timeline.bar", { key: issue.key, title: issue.title, dates })}
      aria-describedby={movable ? keysId : undefined}
      className={cn(
        "group/bar",
        barClass,
        movable && "cursor-grab",
        dragged && "z-[3] cursor-grabbing",
      )}
      style={{ left, width, ...inset, ...workTint(work.group, status) }}
    >
      <span
        className={cn(
          statusSurface(issue),
          surfaceClass,
          "transition-shadow",
          dragged && "shadow-md",
        )}
      >
        {done > 0 && (
          <span
            className="absolute inset-y-0 left-0 bg-[color-mix(in_oklab,var(--tint)_35%,transparent)]"
            style={{ width: `${done}%` }}
          />
        )}
        {work.overdue && <span className="absolute inset-y-0 right-0 w-1 bg-(--tag-red)" />}
        {width >= textRoom && !cut && (
          <span className={cn(textClass, "px-1.5")}>
            <span className="truncate tabular-nums">
              {t("planning.timeline.days", { count: days })}
            </span>
          </span>
        )}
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

/** What a time takes at most, in the language and font of the person. So all bars look alike. */
const longestTime = () => titleWidth(formatElapsed((20 * 60 + 50) * 60, true));
/** The sides of a bar, and a picture with the gap behind it. */
const sides = 14;
const pictureWidth = 24;

/**
 * What waits or runs, in the place of the present: who has it, and for how long. These are not its
 * dates, so nothing can be pulled here.
 */
export function NowBar({
  work,
  status,
  person,
  left,
  width,
  cut,
}: BarPlace & { work: Work; status: Status | undefined; person: Person | undefined }) {
  // What fits changes with the time.
  useMinute();
  const { issue, group, since } = work;
  const waits = group === "waiting";
  const what = waits ? waitName(issue, status) : (status?.name ?? "");
  const room = width - sides - (person ? pictureWidth : 0);
  // The mark beside the title says already what it waits for, so the time comes first, and before
  // the picture too.
  const time = since === null ? "" : formatElapsed((Date.now() - since) / 1000, true);
  const whole = waits && titleWidth(`${what}, ${time}`) <= room;
  const hasTime = since !== null && longestTime() <= width - sides;
  const hasPicture = !hasTime || longestTime() <= room;
  const hasText = since === null ? waits || !person : hasTime;
  return (
    <button
      type="button"
      data-part="bar"
      onClick={() => openIssue(issue.key)}
      title={`${issue.key} ${issue.title}`}
      className={barClass}
      style={{ left, width, ...inset, ...workTint(group, status) }}
    >
      <span className="sr-only">{`${issue.key} ${issue.title}, `}</span>
      <span className={cn(statusSurface(issue), surfaceClass)}>
        <span className={cn(textClass, "gap-2 pr-1.5 pl-1", cut && "invisible")}>
          {person && hasPicture && (
            <UserAvatar user={person} size="xs" decorative className={avatarOnStatus} />
          )}
          <span className={cn("truncate tabular-nums first:pl-0.5", !hasText && "sr-only")}>
            {since === null ? what : <WorkTime work={work} status={status} short bare={!whole} />}
          </span>
        </span>
      </span>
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
