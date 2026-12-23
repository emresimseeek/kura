import type { ReactNode } from "react";
import { Button } from "@/components/ui/button";
import { t } from "@/i18n";
import { formatDay } from "@/lib/format";
import { cn } from "@/lib/utils";
import type { View } from "./period";

/**
 * Says why there is nothing to see. In a month it lies above the days, which can still be used, and
 * lines have it below them.
 */
export function Nothing({
  floating,
  narrow,
  none,
  filtered,
  writable,
  view,
  nearest,
  onGoTo,
  onClear,
  onOpenList,
}: {
  floating: boolean;
  /** Too narrow to drag something onto a day. */
  narrow: boolean;
  /** There is no issue with a date at all, not only none in these days. */
  none: boolean;
  filtered: boolean;
  writable: boolean;
  view: View;
  nearest: string | null;
  onGoTo: (day: string) => void;
  onClear: () => void;
  /** Undefined when the list is open or empty. */
  onOpenList: (() => void) | undefined;
}) {
  let title = t(
    view === "month" ? "planning.calendar.nothingMonth" : "planning.calendar.nothingWeek",
  );
  let text: string | null = null;
  let action: ReactNode = nearest && (
    <Button variant="outline" onClick={() => onGoTo(nearest)}>
      {t("planning.calendar.goTo", { date: formatDay(nearest) })}
    </Button>
  );
  if (none && filtered) {
    title = t("planning.calendar.nothingFound");
    action = (
      <Button variant="outline" onClick={onClear}>
        {t("planning.clearFilters")}
      </Button>
    );
  } else if (none) {
    title = t("planning.calendar.emptyTitle");
    text = t(
      !writable
        ? "planning.calendar.emptyRead"
        : narrow
          ? "planning.calendar.emptyList"
          : "planning.calendar.emptyDescription",
    );
    action = onOpenList && (
      <Button variant="outline" onClick={onOpenList}>
        {t("planning.calendar.openUndated")}
      </Button>
    );
  }
  return (
    <div
      className={
        floating
          ? "pointer-events-none absolute inset-x-0 bottom-6 z-20 flex justify-center px-6"
          : // It begins where the names of the days do.
            "px-(--gutter) py-6 @xl:pl-[calc(var(--gutter)+1.5rem)]"
      }
    >
      <div
        className={cn(
          "flex gap-x-4 gap-y-3",
          floating
            ? "pointer-events-auto max-w-xl items-center rounded-lg border bg-popover p-3 pl-4 shadow-md"
            : "flex-col items-start",
        )}
      >
        <div className="grid min-w-0 gap-0.5">
          <p className="font-medium">{title}</p>
          {text && <p className="text-muted-foreground">{text}</p>}
        </div>
        {action && <div className="shrink-0">{action}</div>}
      </div>
    </div>
  );
}
