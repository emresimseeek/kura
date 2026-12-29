import type { ReleaseNewsEntry } from "@/api/types";
import { Line, range, Waiting } from "@/components/skeletons";
import { cn } from "@/lib/utils";

/** Formats YYYY-MM-DD in UTC so the day never shifts across time zones. */
export function formatNewsDate(value: string, locale: string): string {
  const [year, month, day] = value.split("-").map(Number);
  if (
    year === undefined ||
    month === undefined ||
    day === undefined ||
    !Number.isFinite(year) ||
    !Number.isFinite(month) ||
    !Number.isFinite(day)
  ) {
    return value;
  }
  return new Intl.DateTimeFormat(locale, {
    day: "numeric",
    month: "short",
    year: "numeric",
    timeZone: "UTC",
  }).format(new Date(Date.UTC(year, month - 1, day)));
}

export function NewsEntryList({
  items,
  locale,
  compact = false,
}: {
  items: ReleaseNewsEntry[];
  locale: string;
  compact?: boolean;
}) {
  return (
    <ul className="divide-y">
      {items.map((item) => {
        const lines = compact ? item.lines.slice(0, 3) : item.lines;
        const meta = compact
          ? `v${item.version}`
          : `v${item.version} · ${formatNewsDate(item.date, locale)}`;
        return (
          <li key={item.version} className={cn(compact ? "px-5 py-3.5" : "py-6 first:pt-0")}>
            <div
              className={cn(
                "flex min-w-0 gap-1",
                compact
                  ? "items-baseline justify-between gap-4"
                  : "flex-col sm:flex-row sm:items-baseline sm:justify-between sm:gap-6",
              )}
            >
              <h3
                className={cn(
                  "min-w-0 break-words font-semibold text-foreground leading-snug",
                  compact ? "text-sm" : "text-[15px]",
                )}
              >
                {item.title}
              </h3>
              <span className="shrink-0 whitespace-nowrap text-muted-foreground text-xs tabular-nums">
                {meta}
              </span>
            </div>
            <ul className={cn(compact ? "mt-2 space-y-1.5" : "mt-3 max-w-3xl space-y-2")}>
              {lines.map((line) => (
                <li
                  key={line}
                  data-list-item=""
                  className={cn(
                    "flex items-start gap-2.5 text-muted-foreground leading-relaxed",
                    compact ? "text-[13px]" : "text-sm",
                  )}
                >
                  <span
                    aria-hidden="true"
                    className={cn(
                      "shrink-0 rounded-full",
                      compact
                        ? "mt-[0.5em] size-1.5 border border-muted-foreground/60"
                        : "mt-[0.65em] size-1 bg-muted-foreground/75",
                    )}
                  />
                  <span className="min-w-0 break-words">{line}</span>
                </li>
              ))}
            </ul>
          </li>
        );
      })}
    </ul>
  );
}

export function NewsSkeleton({ rows = 3, compact = false }: { rows?: number; compact?: boolean }) {
  return (
    <Waiting className="divide-y">
      {range(rows).map((row) => (
        <div
          key={row}
          className={cn(compact ? "space-y-2.5 px-5 py-4" : "space-y-3 py-6 first:pt-0")}
        >
          <div className="flex items-center justify-between gap-4">
            <Line width={compact ? "68%" : "45%"} />
            <Line small width={compact ? 44 : 112} />
          </div>
          <div className="space-y-2">
            <Line small width="92%" />
            <Line small width="84%" />
            {!compact && <Line small width="76%" />}
          </div>
        </div>
      ))}
    </Waiting>
  );
}
