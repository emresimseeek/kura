import { ToggleGroup, ToggleGroupItem } from "@/components/ui/toggle-group";
import { t } from "@/i18n";
import { PeriodTitle } from "../calendar/period";
import { DateNav } from "../date-nav";
import { dayText, type Span, type Zoom, zoomSteps, zooms } from "./scale";

interface TimelineHeadProps {
  /** The days in view. */
  view: Span;
  zoom: Zoom;
  onZoom: (dayWidth: number) => void;
  onStep: (by: 1 | -1) => void;
  onToday: () => void;
  todayInView: boolean;
}

/** Which time is in view, and the ways to another one. Stands where the calendar has the same. */
export function TimelineHead(props: TimelineHeadProps) {
  const { view, zoom, onZoom, onStep, onToday, todayInView } = props;
  const months = {
    from: dayText(view[0]),
    to: dayText(Math.max(view[0], view[1] - 1)),
  };
  return (
    <div className="flex shrink-0 flex-wrap items-center gap-x-2 gap-y-3 @max-xl:px-(--gutter) @max-xl:py-3 @xl:pb-4">
      <h2 className="mr-auto min-w-0 truncate text-xl leading-8">
        <span className="@max-4xl:hidden">
          <PeriodTitle {...months} />
        </span>
        <span className="@4xl:hidden">
          <PeriodTitle {...months} short />
        </span>
      </h2>
      <ToggleGroup
        type="single"
        variant="outline"
        spacing={0}
        value={zoom}
        onValueChange={(next) => next && onZoom(zooms[next as Zoom])}
        aria-label={t("planning.timeline.zoom")}
        className="*:border-border! dark:*:border-input! @max-2xl:order-last @max-2xl:w-full @max-2xl:*:flex-1"
      >
        {zoomSteps.map((name) => (
          <ToggleGroupItem key={name} value={name} className="px-3!">
            {t(`planning.timeline.${name}`)}
          </ToggleGroupItem>
        ))}
      </ToggleGroup>
      <DateNav
        labels={{
          group: t("planning.timeline.time"),
          previous: t("planning.timeline.earlier"),
          next: t("planning.timeline.later"),
        }}
        onPrevious={() => onStep(-1)}
        onToday={onToday}
        onNext={() => onStep(1)}
        todayInView={todayInView}
      />
    </div>
  );
}
