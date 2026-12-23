import { type CSSProperties, Fragment, type ReactNode, useMemo } from "react";
import { Line, Loading, range, Waiting, widthOf } from "@/components/skeletons";
import { Skeleton } from "@/components/ui/skeleton";
import { IssueToolbarSkeleton } from "@/features/issues/skeletons";
import { useKnownProject } from "@/features/shell/scope";
import { TopBar } from "@/features/shell/top-bar";
import { useProbablyToday } from "@/hooks/use-today";
import { useWeekStart } from "@/hooks/use-week-start";
import { t } from "@/i18n";
import { cn } from "@/lib/utils";
import { TimelineHead } from "./head";
import {
  barInset,
  barPlace,
  epicHeight,
  headingGround,
  laneClass,
  nameCellClass,
  namesStore,
  namesWidth,
  plansHeight,
  rowHeight,
} from "./layout";
import { dayNumber, dayWidthStore, placeAt, rangeOf, type TimeScale, ticks, zoomAt } from "./scale";
import { ScaleHead, ScaleLines } from "./scale-head";
import { useTimeView } from "./use-time-view";

const nothing = () => {};

/** What waits, runs and is late, where the names are too narrow for it. */
export function SummaryLine({ children }: { children: ReactNode }) {
  return (
    <div className="hidden h-9 shrink-0 items-center border-b px-(--gutter) text-muted-foreground text-xs @max-xl:flex">
      <span className="min-w-0 truncate">{children}</span>
    </div>
  );
}

export function SummarySkeleton() {
  return (
    <Waiting>
      <Line small width={160} className="h-5" />
    </Waiting>
  );
}

/** Which places around the present have a number, for each epic. */
const numbers = [
  [-2, -1, 0, 1],
  [-1, 0, 1, 3],
  [-2, 0, 2],
] as const;

/** The rows while the issues load, as wide as the box. Compare EpicLine and IssueLine. */
export function TimelineRowsSkeleton({
  width,
  left,
  scale,
  weekStartsOn,
}: {
  width: number;
  /** The first pixel of the days that is in view. */
  left: number;
  scale: TimeScale;
  weekStartsOn: number;
}) {
  const { zoom, today } = scale;
  const now = placeAt(zoom, today, weekStartsOn);
  const length = now.end - now.start;
  const box = (first: number, end: number) => {
    const place = barPlace(scale, first, end);
    return {
      left: place.left - left,
      width: place.right - place.left,
      top: barInset,
      bottom: barInset,
    };
  };
  return (
    <Loading className="sticky left-0 z-10 flex grow flex-col overflow-hidden" style={{ width }}>
      {numbers.map((places, epic) => (
        // biome-ignore lint/suspicious/noArrayIndexKey: they never change
        <Fragment key={epic}>
          <div className="flex" style={{ height: epicHeight }}>
            <div
              className={cn(
                nameCellClass,
                headingGround,
                "[&_[data-slot=skeleton]]:bg-foreground/10",
              )}
            >
              <Skeleton className="size-4 shrink-0" />
              <Skeleton className="size-4 shrink-0 @max-xl:hidden" />
              <Line width={widthOf(epic * 3, 45, 80)} className="flex-1" />
              <Line small width={40} className="shrink-0 @max-xl:hidden" />
            </div>
            <div
              className={cn(
                laneClass,
                headingGround,
                "overflow-clip border-border [&_[data-slot=skeleton]]:bg-foreground/10",
              )}
            >
              {places.map((place) => {
                const at = placeAt(zoom, now.start + place * length, weekStartsOn);
                return <Skeleton key={place} className="absolute" style={box(at.start, at.end)} />;
              })}
            </div>
          </div>
          {range(2).map((row) => (
            <div key={row} className="flex" style={{ height: rowHeight }}>
              <div className={cn(nameCellClass, "border-b-border/60 bg-background")}>
                <span className="w-4 shrink-0 @max-xl:hidden" />
                <Skeleton className="size-4 shrink-0 rounded-full" />
                <Line width={widthOf(epic * 3 + row + 1, 50, 90)} className="flex-1" />
              </div>
              <div className={cn(laneClass, "overflow-clip")}>
                <Skeleton className="absolute" style={box(now.start, now.end)} />
              </div>
            </div>
          ))}
        </Fragment>
      ))}
      <div className="w-(--names) grow border-r" />
    </Loading>
  );
}

/** The line of sprints and releases, as long as nobody knows whether there are any. */
export function PlansSkeleton() {
  return (
    <div data-part="plans" className="border-b" style={{ height: plansHeight }}>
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
    weekStartsOn,
    onDayWidth: nothing,
    names: (box) => namesWidth(chosenNames, box),
  });
  const { scale } = time;
  const parts = { scale, weekStartsOn, ...ticks(zoom, time.days, weekStartsOn) };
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
      <SummaryLine>
        <SummarySkeleton />
      </SummaryLine>
      <div
        className="relative isolate flex min-h-0 flex-1 flex-col overflow-clip"
        style={{ "--names": `${time.names}px` } as CSSProperties}
      >
        <div ref={time.scroller} className="min-h-0 flex-1 overflow-auto">
          <div
            className="flex min-h-full flex-col transition-none"
            style={{ width: time.names + scale.width }}
          >
            <ScaleHead {...parts} left={time.left} summary={<SummarySkeleton />}>
              <PlansSkeleton />
            </ScaleHead>
            <div className="relative flex shrink-0 grow flex-col">
              <ScaleLines {...parts} left={time.left} />
              <TimelineRowsSkeleton {...parts} width={time.box} left={time.left} />
            </div>
          </div>
        </div>
      </div>
    </>
  );
}
