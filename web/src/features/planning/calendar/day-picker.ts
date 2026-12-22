import { enUS, tr } from "react-day-picker/locale";
import { getLocale } from "@/i18n";
import { parseDay, toDay } from "@/lib/format";

/**
 * The small month beside the calendar and on a phone. Today is the same round mark as in the large
 * one, a dot stands below each day with issues, and the days that are on screen have a surface.
 */
export function dayPickerProps({
  today,
  weekStartsOn,
  hasIssues,
  shown,
  onSelect,
}: {
  today: string;
  weekStartsOn: 0 | 1 | 6;
  hasIssues: (day: string) => boolean;
  /** The first and last day of the week on screen. */
  shown?: [string, string];
  onSelect: (day: string) => void;
}) {
  return {
    locale: getLocale() === "tr" ? tr : enUS,
    weekStartsOn,
    today: parseDay(today),
    onDayClick: (date: Date) => onSelect(toDay(date)),
    modifiers: {
      busy: (date: Date) => hasIssues(toDay(date)),
      shown: shown ? { from: parseDay(shown[0]), to: parseDay(shown[1]) } : false,
    },
    modifiersClassNames: {
      busy: "after:pointer-events-none after:absolute after:bottom-0.5 after:left-1/2 after:z-20 after:size-1 after:-translate-x-1/2 after:rounded-full after:bg-muted-foreground",
      today:
        "[&_button]:rounded-full [&_button]:bg-primary [&_button]:text-primary-foreground after:bg-primary-foreground!",
      shown: "bg-muted first:rounded-l-md last:rounded-r-md",
    },
  };
}
