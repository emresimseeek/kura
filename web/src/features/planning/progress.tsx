import { Progress } from "@/components/ui/progress";
import { t } from "@/i18n";

/** How many issues are done, as a bar and as words. Both have fixed places, so that rows line up. */
export function IssueProgress({ done, total }: { done: number; total: number }) {
  const text = t("planning.progress", { done, total });
  return (
    <div className="flex min-w-0 items-center gap-x-2 text-muted-foreground text-xs tabular-nums">
      <Progress
        aria-label={text}
        value={total ? (done / total) * 100 : 0}
        className="w-20 min-w-8 @xl:w-24 @xl:shrink-0"
      />
      <span className="shrink-0 @xl:w-28 @xl:text-right">{text}</span>
    </div>
  );
}
