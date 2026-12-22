import type { PublicIssue, PublicProject, Status } from "@/api/types";
import { IssueTypeIcon, PriorityIcon, StatusIcon } from "@/components/issue-icons";
import { LabelBadge } from "@/components/label-badge";
import { GroupHeader } from "@/components/layout";
import { t } from "@/i18n";
import { formatDay, formatNumber } from "@/lib/format";
import { cn } from "@/lib/utils";
import { groupBy } from "../group";
import { publicRowClass } from "../skeletons";
import { VirtualList } from "../virtual-list";
import { PublicIssueLink } from "./issue-link";
import type { PublicLookup } from "./lookup";

type Row = { status: Status; count: number } | { issue: PublicIssue };

export function PublicList({
  project,
  issues,
  lookup,
}: {
  project: PublicProject;
  issues: PublicIssue[];
  lookup: PublicLookup;
}) {
  const groups = groupBy(issues, (issue) => issue.status_id);
  const rows = project.statuses.flatMap((status): Row[] => {
    const items = groups.get(status.id) ?? [];
    if (items.length === 0) return [];
    return [{ status, count: items.length }, ...items.map((issue) => ({ issue }))];
  });

  return (
    <VirtualList
      items={rows}
      itemKey={(row) => ("issue" in row ? row.issue.id : row.status.id)}
      height={() => 36}
      label={project.name}
      className="pb-(--gutter)"
    >
      {(row) =>
        "issue" in row ? (
          <IssueLine projectId={project.id} issue={row.issue} lookup={lookup} />
        ) : (
          <GroupHeader
            icon={<StatusIcon status={row.status} decorative />}
            title={row.status.name}
            facts={formatNumber(row.count)}
          />
        )
      }
    </VirtualList>
  );
}

function IssueLine({
  projectId,
  issue,
  lookup,
}: {
  projectId: string;
  issue: PublicIssue;
  lookup: PublicLookup;
}) {
  const type = lookup.type(issue);
  const labels = lookup.labels(issue);
  return (
    <PublicIssueLink
      projectId={projectId}
      issueKey={issue.key}
      className={cn(publicRowClass, "aria-[current]:bg-muted")}
    >
      <PriorityIcon priority={issue.priority} />
      <span className="min-w-16 shrink-0 text-muted-foreground text-xs tabular-nums @max-xl:hidden">
        {issue.key}
      </span>
      {type && <IssueTypeIcon type={type} className="@max-xl:hidden" />}
      <span className="min-w-0 flex-1 truncate">{issue.title}</span>
      {labels.length > 0 && (
        <span
          title={labels.map((label) => label.name).join(", ")}
          className="ml-2 flex shrink-0 items-center gap-1 @max-4xl:hidden"
        >
          {labels.slice(0, 2).map((label) => (
            <LabelBadge key={label.id} label={label} className="max-w-28" />
          ))}
          {labels.length > 2 && (
            <span className="text-muted-foreground text-xs tabular-nums">+{labels.length - 2}</span>
          )}
        </span>
      )}
      <span className="w-24 shrink-0 text-right text-muted-foreground text-xs tabular-nums @max-xl:hidden">
        {issue.due_date && (
          <>
            <span className="sr-only">{t("planning.dates.due")} </span>
            {formatDay(issue.due_date)}
          </>
        )}
      </span>
    </PublicIssueLink>
  );
}
