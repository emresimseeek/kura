import { Fragment } from "react";
import { t } from "@/i18n";
import type { Work, WorkGroup } from "../work";
import { countText } from "../work-parts";

const groups = ["waiting", "running", "late"] as const satisfies WorkGroup[];
export type OpenGroup = (typeof groups)[number];

/**
 * What a person wants to know first: "3 wait for you, 4 running, 2 late". Each one goes to the next
 * issue of its kind.
 */
export function Summary({ works, onNext }: { works: Work[]; onNext: (group: OpenGroup) => void }) {
  const counts = groups.flatMap((group) => {
    const own = works.filter((work) => inSummary(work, group));
    return own.length > 0 ? [{ group, text: countText(group, own) }] : [];
  });
  if (counts.length === 0) {
    return works.length > 0 ? t("planning.timeline.count", { count: works.length }) : null;
  }
  return counts.map(({ group, text }, index) => (
    <Fragment key={group}>
      {index > 0 && ", "}
      <button
        type="button"
        title={t("planning.timeline.next")}
        onClick={() => onNext(group)}
        className="rounded-sm tabular-nums outline-none hover:text-foreground hover:underline focus-visible:ring-2 focus-visible:ring-ring focus-visible:ring-inset pointer-coarse:py-2"
      >
        {text}
      </button>
    </Fragment>
  ));
}

/** Work over weeks goes on beside the days, so it is not among what runs now. */
export const inSummary = (work: Work, group: OpenGroup) => work.group === group && !work.long;
