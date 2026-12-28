import { Flag } from "lucide-react";
import type { IssueDetail } from "@/api/types";
import { RelativeTime } from "@/components/relative-time";
import { t } from "@/i18n";

/** Who sent a report to Kura and when, shown only to readers of the receiving project. */
export function ReportLine({ issue }: { issue: IssueDetail }) {
  const report = issue.report;
  if (!report) return null;

  return (
    <div className="flex min-w-0 flex-wrap items-center gap-x-2 gap-y-1 text-muted-foreground">
      <Flag aria-hidden="true" className="size-3.5 shrink-0" />
      <span className="min-w-0 wrap-anywhere">
        {t("issues.report.by", { name: report.sender_name || t("common.unknownUser") })}
      </span>
      <span aria-hidden="true">·</span>
      <span className="shrink-0">{t(`issues.report.kind.${report.kind}`)}</span>
      <span aria-hidden="true">·</span>
      <RelativeTime short value={report.created_at} className="shrink-0 tabular-nums" />
    </div>
  );
}
