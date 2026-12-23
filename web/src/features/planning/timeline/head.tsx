import { t } from "@/i18n";
import { PeriodTitle } from "../calendar/period";
import { DateNav } from "../date-nav";
import { TimeLead } from "../time-lead";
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

/** Which time is in view, and the ways to another one. */
export function TimelineHead(props: TimelineHeadProps) {
  const { view, zoom, onZoom, onStep, onToday, todayInView } = props;
  return (
    <TimeLead
      title={
        <span className="block truncate">
          <PeriodTitle from={dayText(view[0])} to={dayText(Math.max(view[0], view[1] - 1))} short />
        </span>
      }
      nav={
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
      }
      view={zoom}
      views={zoomSteps.map((value) => ({ value, label: t(`planning.timeline.by.${value}`) }))}
      label={t("planning.timeline.zoom")}
      onView={(next) => onZoom(zooms[next])}
    />
  );
}
