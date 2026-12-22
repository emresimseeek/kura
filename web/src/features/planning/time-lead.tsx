import type { ReactNode } from "react";
import { ToggleGroup, ToggleGroupItem } from "@/components/ui/toggle-group";

interface TimeLeadProps<T extends string> {
  /** The time in view, a heading of level 2. */
  title: ReactNode;
  /** The DateNav. */
  nav: ReactNode;
  /** How much time is in view at once. */
  view: T;
  views: { value: T; label: string }[];
  /** What the choice between them is about. */
  label: string;
  onView: (next: T) => void;
}

/**
 * The start of the bar of calendar and timeline. The title keeps its width, so that the arrows stay
 * under the pointer while they turn the time. Where it is narrow, the time has a line of its own.
 */
export function TimeLead<T extends string>({
  title,
  nav,
  view,
  views,
  label,
  onView,
}: TimeLeadProps<T>) {
  return (
    <>
      <div className="flex min-w-0 items-center gap-3 @max-3xl:w-full @max-3xl:justify-between">
        <h2 className="min-w-0 text-xl leading-8 @3xl:min-w-52">{title}</h2>
        {nav}
      </div>
      <ToggleGroup
        type="single"
        spacing={1}
        value={view}
        onValueChange={(next) => next && onView(next as T)}
        aria-label={label}
        // At the edge of a line of its own it stands there as one box, whichever is chosen.
        className="@max-3xl:bg-foreground/5"
      >
        {views.map(({ value, label }) => (
          <ToggleGroupItem key={value} value={value} className="@max-xl:px-2">
            {label}
          </ToggleGroupItem>
        ))}
      </ToggleGroup>
    </>
  );
}
