import { ListChecks } from "lucide-react";
import type { Issue } from "@/api/types";
import { t } from "@/i18n";
import { formatNumber } from "@/lib/format";

/** Checked boxes of the description. Renders nothing without any. */
export function ChecklistCount({
  issue,
}: {
  issue: Pick<Issue, "checklist_done" | "checklist_total">;
}) {
  if (issue.checklist_total === 0) return null;
  const label = t("extras.checklist", {
    done: issue.checklist_done,
    total: issue.checklist_total,
  });
  return (
    <span
      className="inline-flex h-5 shrink-0 items-center gap-1 text-muted-foreground text-xs tabular-nums"
      title={label}
    >
      <ListChecks aria-hidden="true" className="size-3.5" />
      <span aria-hidden="true">
        {formatNumber(issue.checklist_done)}/{formatNumber(issue.checklist_total)}
      </span>
      <span className="sr-only">{label}</span>
    </span>
  );
}
