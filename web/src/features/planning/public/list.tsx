import type { PublicIssue, PublicProject, Status } from "@/api/types";
import { IssueTypeIcon, PriorityIcon, StatusIcon } from "@/components/issue-icons";
import { LabelBadge } from "@/components/label-badge";
import { t } from "@/i18n";
import { formatDay, formatNumber } from "@/lib/format";
import { groupBy } from "../group";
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
      height={(row) => ("issue" in row ? 36 : 28)}
      label={project.name}
      className="flex-1"
    >
      {(row) =>
        "issue" in row ? (
          <IssueLine projectId={project.id} issue={row.issue} lookup={lookup} />
        ) : (
          <h2 className="flex h-7 items-center gap-2 border-b bg-muted/40 px-(--gutter) font-medium text-xs">
            <StatusIcon status={row.status} decorative className="size-3.5" />
            <span className="truncate">{row.status.name}</span>
            <span className="font-normal text-muted-foreground tabular-nums">
              {formatNumber(row.count)}
            </span>
          </h2>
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
  return (
    <PublicIssueLink
      projectId={projectId}
      issueKey={issue.key}
      className="flex h-9 items-center gap-2 rounded-none border-b px-(--gutter) hover:bg-muted/60 focus-visible:ring-inset active:bg-muted aria-[current]:bg-muted"
    >
      <PriorityIcon priority={issue.priority} />
      <span className="w-16 shrink-0 truncate text-muted-foreground text-xs tabular-nums max-sm:hidden">
        {issue.key}
      </span>
      {type && <IssueTypeIcon type={type} className="max-sm:hidden" />}
      <span className="truncate">{issue.title}</span>
      <span className="ml-auto flex shrink-0 items-center gap-1 max-md:hidden">
        {lookup.labels(issue).map((label) => (
          <LabelBadge key={label.id} label={label} />
        ))}
      </span>
      <span className="w-20 shrink-0 text-right text-muted-foreground text-xs tabular-nums max-md:ml-auto max-sm:hidden">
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
