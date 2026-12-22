import { type CSSProperties, useMemo } from "react";
import { Line, Loading, range, Waiting, widthOf } from "@/components/skeletons";
import { Skeleton } from "@/components/ui/skeleton";
import { IssueToolbarSkeleton } from "@/features/issues/skeletons";
import { useKnownProject } from "@/features/shell/scope";
import { TopBar } from "@/features/shell/top-bar";
import { useProbablyToday } from "@/hooks/use-today";
import { useWeekStart } from "@/hooks/use-week-start";
import { t } from "@/i18n";
import { TimelineHead } from "./head";
import {
  barHeight,
  laneClass,
  nameCellClass,
  namesStore,
  namesWidth,
  plansHeight,
  rowHeight,
} from "./layout";
import { dayNumber, dayWidthStore, rangeOf, ticks, zoomAt } from "./scale";
import { ScaleHead, ScaleLines } from "./scale-head";
import { useTimeView } from "./use-time-view";

const nothing = () => {};

/** Where bars stand, in percent of the days in view: the left end and the width. */
const bars = [
  [4, 22],
  [12, 14],
  [18, 30],
  [30, 12],
  [28, 26],
  [44, 18],
  [40, 34],
  [58, 16],
] as const;

/** The rows while the issues load, as wide as the box. Compare TimelineRow. */
export function TimelineRowsSkeleton({ width }: { width: number }) {
  return (
    <Loading className="sticky left-0 z-10 overflow-hidden" style={{ width }}>
      {range(12).map((row) => {
        const [left, length] = bars[row % bars.length] ?? bars[0];
        return (
          <div key={row} className="flex" style={{ height: rowHeight }}>
            <div className={`${nameCellClass} border-r bg-background`}>
              <Skeleton className="size-4 shrink-0 @max-xl:hidden" />
              <Line small width={44} className="shrink-0 @max-2xl:hidden" />
              <Line width={widthOf(row, 45, 90)} className="flex-1" />
              <Skeleton className="size-3.5 shrink-0 rounded-full @max-xl:hidden" />
              <Line small width={40} className="w-16 shrink-0 justify-end @max-xl:hidden" />
            </div>
            <div className={laneClass}>
              <Skeleton
                className="absolute"
                style={{
                  left: `${left}%`,
                  width: `${length}%`,
                  height: barHeight,
                  top: (rowHeight - barHeight) / 2,
                }}
              />
            </div>
          </div>
        );
      })}
    </Loading>
  );
}

/** The line of sprints and releases, as long as nobody knows whether there are any. */
export function PlansSkeleton() {
  return (
    <div className="border-b" style={{ height: plansHeight }}>
      <Waiting className="flex h-full items-center px-2">
        <Line small width={160} />
      </Waiting>
    </div>
  );
}

/** Compare TimelineView. The days are known, only the rows are not. */
export function TimelineScreenSkeleton() {
  const project = useKnownProject();
  const today = dayNumber(useProbablyToday());
  const weekStartsOn = useWeekStart();
  const dayWidth = dayWidthStore.use();
  const zoom = zoomAt(dayWidth);
  const chosenNames = namesStore.use();
  const days = useMemo(() => rangeOf(today, []), [today]);
  const time = useTimeView({
    range: days,
    today,
    dayWidth,
    onDayWidth: nothing,
    names: (box) => namesWidth(chosenNames, box),
  });
  const [from, to] = days;
  const scale = { zoom, from, dayWidth, today, ...ticks(zoom, time.days, weekStartsOn) };
  return (
    <>
      <TopBar title={t("common.nav.timeline")} />
      <IssueToolbarSkeleton
        project={project}
        lead={
          <TimelineHead
            view={time.days}
            zoom={zoom}
            onZoom={nothing}
            onStep={nothing}
            onToday={nothing}
            todayInView
          />
        }
      />
      <div
        className="relative isolate flex min-h-0 flex-1 flex-col overflow-clip"
        style={{ "--names": `${time.names}px` } as CSSProperties}
      >
        <div ref={time.scroller} className="min-h-0 flex-1 overflow-auto">
          <div
            className="flex min-h-full flex-col transition-none"
            style={{ width: time.names + (to - from + 1) * dayWidth }}
          >
            <ScaleHead {...scale} left={time.left} issues={0}>
              <PlansSkeleton />
            </ScaleHead>
            <div className="relative flex shrink-0 grow flex-col">
              <ScaleLines {...scale} />
              <TimelineRowsSkeleton width={time.box} />
            </div>
          </div>
        </div>
      </div>
    </>
  );
}
