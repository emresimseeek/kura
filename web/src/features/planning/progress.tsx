import { Progress } from "@/components/ui/progress";
import { t } from "@/i18n";
import { cn } from "@/lib/utils";

/**
 * How many issues are done, as a bar and as words. Both have fixed places, so that rows line up.
 * A single one stands among other facts in their size. Where there is little room it is only words.
 */
export function IssueProgress({
  done,
  total,
  single = false,
}: {
  done: number;
  total: number;
  single?: boolean;
}) {
  const text = t("planning.progress", { done, total });
  return (
    <div
      className={cn(
        "flex min-w-0 items-center gap-x-2 text-muted-foreground tabular-nums",
        !single && "text-xs",
      )}
    >
      <Progress
        aria-label={text}
        value={total ? (done / total) * 100 : 0}
        className={cn("w-20 min-w-8", single ? "shrink-0 @max-xl:hidden" : "@xl:w-24 @xl:shrink-0")}
      />
      <span className={cn("shrink-0", !single && "@xl:w-28 @xl:text-right")}>{text}</span>
    </div>
  );
}
