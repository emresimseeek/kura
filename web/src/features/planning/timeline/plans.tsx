import type { Release, Sprint } from "@/api/types";
import { cn } from "@/lib/utils";
import { ReleaseMark, SprintMark } from "../calendar/day-cell";
import { plansHeight, titleWidth } from "./layout";
import { dayNumber, type TimeScale } from "./scale";

interface PlansProps {
  sprints: Sprint[];
  releases: Release[];
  scale: TimeScale;
}

/** What a mark is wide besides its name: icon, gap, room at the sides and border. */
const markRoom = 30;
/** Below this a name is no longer worth its place. */
const leastName = 48;

/** Sprints as a line below their name, and releases on their day, as in the calendar. */
export function Plans({ sprints, releases, scale: { placeOf } }: PlansProps) {
  if (sprints.length === 0 && releases.length === 0) return null;
  const flags = releases
    .flatMap((release) =>
      release.release_date ? [{ release, at: placeOf(dayNumber(release.release_date) + 0.5) }] : [],
    )
    .sort((a, b) => a.at - b.at)
    .map((flag, index, all) => {
      const half = (titleWidth(flag.release.name) + markRoom) / 2;
      const near = [all[index - 1], all[index + 1]];
      const short = near.some((other) => other && Math.abs(other.at - flag.at) < half * 2 + 4);
      return { ...flag, short, half: short ? 12 : half };
    });
  return (
    <div
      data-part="plans"
      className="relative isolate overflow-clip border-b"
      style={{ height: plansHeight }}
    >
      {sprints.map((sprint) => {
        if (!sprint.start_date || !sprint.end_date) return null;
        const left = placeOf(dayNumber(sprint.start_date));
        const width = placeOf(dayNumber(sprint.end_date) + 1) - left;
        // The name ends before the first release of the sprint.
        const flag = flags.find(({ at, half }) => at + half > left && at - half < left + width);
        const room = Math.min(width, flag ? flag.at - flag.half - left : width) - 4;
        return (
          <span
            key={sprint.id}
            className="absolute inset-y-0"
            style={{ left: left + 1, width: width - 2 }}
          >
            {room >= leastName && (
              <span className="block h-full" style={{ width: room }}>
                <SprintMark
                  sprint={sprint}
                  className="sticky left-[calc(var(--names)+0.5rem)] ml-2 h-7 focus-visible:ring-inset w-fit max-w-[calc(100%-0.5rem)]"
                />
              </span>
            )}
            <span
              className={cn(
                "absolute inset-x-0 bottom-0.5 h-0.5 rounded-full",
                sprint.state === "active" ? "bg-foreground/25" : "bg-foreground/12",
              )}
            />
          </span>
        );
      })}
      {flags.map(({ release, at, short }) => (
        <span
          key={release.id}
          className="absolute top-1 flex max-w-40 -translate-x-1/2"
          style={{ left: at }}
        >
          <ReleaseMark release={release} short={short} />
        </span>
      ))}
    </div>
  );
}

/** The day of each release, down through all rows. */
export function ReleaseLines({ releases, scale }: Omit<PlansProps, "sprints">) {
  return releases.map(
    (release) =>
      release.release_date && (
        <span
          key={release.id}
          aria-hidden="true"
          className="pointer-events-none absolute inset-y-0 border-foreground/30 border-l border-dashed"
          style={{ left: scale.placeOf(dayNumber(release.release_date) + 0.5) }}
        />
      ),
  );
}
