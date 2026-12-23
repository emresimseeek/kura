import { formatElapsed } from "@/features/issues/duration";
import { t } from "@/i18n";

/** How many weeks a report has, unless there were too many issues to read. */
export const flowWeeks = 12;

const units = [
  { name: "days", seconds: 86_400 },
  { name: "hours", seconds: 3_600 },
  { name: "minutes", seconds: 60 },
] as const;

/** The largest unit of which the longest time has two or more, so that an axis has whole steps. */
export function unitOf(times: (number | null)[]) {
  const longest = Math.max(0, ...times.map((time) => time ?? 0));
  return units.find((unit) => longest >= 2 * unit.seconds) ?? units[2];
}

/** The usual time as a sentence. Less than a minute is no time to put into one. */
export const usualText = (seconds: number) =>
  seconds < 60
    ? t("planning.flow.usualMoment")
    : t("planning.flow.usual", { time: formatElapsed(seconds) });
