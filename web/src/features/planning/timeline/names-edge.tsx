import { WidthEdge } from "@/components/width-edge";
import { t } from "@/i18n";
import { namesLimits, namesStore } from "./layout";

/** The edge between the names and the days. Dragging it gives the titles more or less room. */
export function NamesEdge({ width }: { width: number }) {
  return (
    <WidthEdge
      label={t("planning.timeline.names")}
      width={width}
      min={namesLimits.min}
      max={namesLimits.max}
      onDrag={namesStore.set}
      onChange={namesStore.set}
      onReset={() => namesStore.set(namesLimits.standard)}
      left={width}
      className="z-30 @max-xl:hidden pointer-coarse:hidden"
    />
  );
}
