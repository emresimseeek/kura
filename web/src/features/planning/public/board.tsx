import { CalendarDays } from "lucide-react";
import { type CSSProperties, useState } from "react";
import type { PublicIssue, PublicProject } from "@/api/types";
import {
  boardClass,
  boardColumns,
  ColumnHeading,
  cardsClass,
  columnClass,
} from "@/components/board";
import { IssueTypeIcon, PriorityIcon } from "@/components/issue-icons";
import { LabelBadge } from "@/components/label-badge";
import { t } from "@/i18n";
import { formatDay } from "@/lib/format";
import { scrollbarWidth } from "@/lib/scrollbar";
import { cn } from "@/lib/utils";
import { groupBy } from "../group";
import { VirtualList } from "../virtual-list";
import { PublicIssueLink } from "./issue-link";
import type { PublicLookup } from "./lookup";

interface PublicViewProps {
  project: PublicProject;
  issues: PublicIssue[];
  lookup: PublicLookup;
}

/** The same columns and cards as on the board of the project, only to read. */
export function PublicBoard({ project, issues, lookup }: PublicViewProps) {
  const [scrollbar] = useState(scrollbarWidth);
  const columns = groupBy(issues, (issue) => issue.status_id);
  return (
    <div
      className="flex min-h-0 min-w-0 flex-1 flex-col [container-type:size]"
      style={{ "--scrollbar": `${scrollbar}px` } as CSSProperties}
    >
      <div className="min-h-0 flex-1 overflow-x-auto overflow-y-hidden overscroll-contain">
        <div className={boardClass} style={boardColumns(project.statuses.length)}>
          {project.statuses.map((status) => {
            const items = columns.get(status.id) ?? [];
            return (
              <section key={status.id} className={cn(columnClass, "flex flex-col")}>
                <ColumnHeading status={status} count={items.length} />
                <div className="-mt-1 flex min-h-0 flex-1 flex-col">
                  <VirtualList
                    items={items}
                    itemKey={(issue) => issue.id}
                    height={() => 98}
                    gap={8}
                    label={status.name}
                    className={cardsClass}
                  >
                    {(issue) => <Card projectId={project.id} issue={issue} lookup={lookup} />}
                  </VirtualList>
                </div>
              </section>
            );
          })}
        </div>
      </div>
    </div>
  );
}

function Card({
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
      className="grid gap-2 rounded-lg border bg-card p-3 hover:border-foreground/20 focus-visible:ring-inset active:bg-muted/60 aria-[current]:border-foreground/30 aria-[current]:bg-muted/60"
    >
      <span className="flex h-5 items-center gap-2">
        {type && <IssueTypeIcon type={type} />}
        <span className="truncate text-muted-foreground text-xs tabular-nums">{issue.key}</span>
        {issue.priority !== "none" && (
          <PriorityIcon priority={issue.priority} className="ml-auto" />
        )}
      </span>
      <span className="line-clamp-3 break-words">{issue.title}</span>
      {labels.length > 0 && (
        <span className="flex flex-wrap gap-1">
          {labels.map((label) => (
            <LabelBadge key={label.id} label={label} />
          ))}
        </span>
      )}
      {(issue.due_date || issue.child_count > 0) && (
        <span className="flex min-h-5 flex-wrap items-center gap-x-3 text-muted-foreground text-xs tabular-nums">
          {issue.due_date && (
            <span className="flex items-center gap-1">
              <CalendarDays aria-label={t("planning.dates.due")} className="size-3.5" />
              {formatDay(issue.due_date)}
            </span>
          )}
          {issue.child_count > 0 && (
            <span>
              {t("planning.progress", { done: issue.child_done_count, total: issue.child_count })}
            </span>
          )}
        </span>
      )}
    </PublicIssueLink>
  );
}
