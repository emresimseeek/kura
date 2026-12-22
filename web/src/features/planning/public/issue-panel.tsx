import type { ReactNode } from "react";
import { usePublicIssue } from "@/api/public";
import type { PublicIssue, PublicProject } from "@/api/types";
import { Markdown } from "@/components/editor";
import { ErrorState } from "@/components/error-state";
import { IssueTypeIcon, PriorityIcon, StatusIcon } from "@/components/issue-icons";
import { LabelBadge } from "@/components/label-badge";
import { TextSkeleton } from "@/components/skeletons";
import { Sheet, SheetContent, SheetDescription, SheetTitle } from "@/components/ui/sheet";
import { t } from "@/i18n";
import { formatDay } from "@/lib/format";
import { PublicIssueLink } from "./issue-link";
import type { PublicLookup } from "./lookup";

interface PublicIssuePanelProps {
  project: PublicProject;
  /** The issue in the address, usually its key. */
  issueRef: string;
  issues: PublicIssue[];
  lookup: PublicLookup;
  onClose: () => void;
}

export function PublicIssuePanel({
  project,
  issueRef,
  issues,
  lookup,
  onClose,
}: PublicIssuePanelProps) {
  const detail = usePublicIssue(project.id, issueRef);
  // The list knows everything but the text, so the panel is never empty for long.
  const issue = detail.data ?? issues.find((item) => item.key === issueRef || item.id === issueRef);

  return (
    <Sheet open onOpenChange={(open) => !open && onClose()}>
      <SheetContent className="gap-0 overflow-y-auto data-[side=right]:w-full data-[side=right]:sm:max-w-xl">
        <div className="flex h-13 shrink-0 items-center px-(--gutter) text-muted-foreground text-xs">
          <SheetDescription className="text-xs tabular-nums">
            {issue?.key ?? issueRef}
          </SheetDescription>
        </div>
        {issue ? (
          <div className="grid grid-cols-1 gap-5 px-(--gutter) pb-8">
            <SheetTitle className="break-words text-lg tracking-tight">{issue.title}</SheetTitle>
            <Properties project={project} issue={issue} issues={issues} lookup={lookup} />
            {detail.data?.description && <Markdown value={detail.data.description} />}
            {detail.isPending && <TextSkeleton lines={4} className="p-0" />}
            {detail.isError && (
              <ErrorState error={detail.error} onRetry={() => void detail.refetch()} />
            )}
            <Children project={project} issue={issue} issues={issues} lookup={lookup} />
          </div>
        ) : (
          <>
            <SheetTitle className="sr-only">{issueRef}</SheetTitle>
            {detail.isPending ? (
              <TextSkeleton />
            ) : (
              <ErrorState
                error={detail.error}
                onRetry={() => void detail.refetch()}
                missing={t("issues.notFoundTitle")}
                messages={{ not_found: t("planning.public.noIssue") }}
              />
            )}
          </>
        )}
      </SheetContent>
    </Sheet>
  );
}

interface PartProps {
  project: PublicProject;
  issue: PublicIssue;
  issues: PublicIssue[];
  lookup: PublicLookup;
}

function Properties({ project, issue, issues, lookup }: PartProps) {
  const status = lookup.status(issue);
  const type = lookup.type(issue);
  const labels = lookup.labels(issue);
  const parent = issues.find((item) => item.id === issue.parent_id);
  return (
    <dl className="grid grid-cols-1 gap-1 border-y py-2">
      {status && (
        <Property label={t("planning.public.status")}>
          <StatusIcon status={status} decorative />
          {status.name}
        </Property>
      )}
      {type && (
        <Property label={t("planning.public.type")}>
          <IssueTypeIcon type={type} decorative />
          {type.name}
        </Property>
      )}
      <Property label={t("planning.public.priority")}>
        <PriorityIcon priority={issue.priority} decorative />
        {t(`common.priority.${issue.priority}`)}
      </Property>
      {labels.length > 0 && (
        <Property label={t("planning.public.labels")}>
          {labels.map((label) => (
            <LabelBadge key={label.id} label={label} />
          ))}
        </Property>
      )}
      {issue.start_date && (
        <Property label={t("planning.startDate")}>{formatDay(issue.start_date)}</Property>
      )}
      {issue.due_date && (
        <Property label={t("planning.dates.due")}>{formatDay(issue.due_date)}</Property>
      )}
      {parent && (
        <Property label={t("planning.public.parent")}>
          <PublicIssueLink
            projectId={project.id}
            issueKey={parent.key}
            className="min-w-0 truncate underline underline-offset-4"
          >
            {parent.key} {parent.title}
          </PublicIssueLink>
        </Property>
      )}
    </dl>
  );
}

function Property({ label, children }: { label: string; children: ReactNode }) {
  return (
    <div className="flex min-h-7 items-center gap-3">
      <dt className="w-24 shrink-0 text-muted-foreground">{label}</dt>
      <dd className="flex min-w-0 flex-wrap items-center gap-1.5 tabular-nums">{children}</dd>
    </div>
  );
}

function Children({ project, issue, issues, lookup }: PartProps) {
  const children = issues.filter((item) => item.parent_id === issue.id);
  if (children.length === 0) return null;
  return (
    <section>
      <h3 className="mb-1 flex items-baseline gap-2 font-medium">
        {t("planning.public.children")}
        <span className="font-normal text-muted-foreground text-xs tabular-nums">
          {t("planning.progress", { done: issue.child_done_count, total: issue.child_count })}
        </span>
      </h3>
      <ul className="divide-y border-y">
        {children.map((child) => {
          const status = lookup.status(child);
          return (
            <li key={child.id}>
              <PublicIssueLink
                projectId={project.id}
                issueKey={child.key}
                className="flex h-9 items-center gap-2 rounded-none px-1 hover:bg-muted/60 focus-visible:ring-inset active:bg-muted"
              >
                {status && <StatusIcon status={status} />}
                <span className="shrink-0 text-muted-foreground text-xs tabular-nums">
                  {child.key}
                </span>
                <span className="truncate">{child.title}</span>
              </PublicIssueLink>
            </li>
          );
        })}
      </ul>
    </section>
  );
}
