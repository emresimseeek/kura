import { Progress } from "@/components/ui/progress";
import { t } from "@/i18n";

/** How many issues are done, as words and as a bar. */
export function IssueProgress({ done, total }: { done: number; total: number }) {
  const text = t("planning.progress", { done, total });
  return (
    <div className="flex items-center gap-2 text-muted-foreground text-xs tabular-nums">
      <Progress aria-label={text} value={total ? (done / total) * 100 : 0} className="w-24" />
      <span>{text}</span>
    </div>
  );
}
