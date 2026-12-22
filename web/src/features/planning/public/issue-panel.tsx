import type { ReactNode } from "react";
import { usePublicIssue } from "@/api/public";
import type { PublicIssue, PublicProject } from "@/api/types";
import { Markdown } from "@/components/editor";
import { ErrorState } from "@/components/error-state";
import { IssueTypeIcon, PriorityIcon, StatusIcon } from "@/components/issue-icons";
import { LabelBadge } from "@/components/label-badge";
import { innerRowClass, Section } from "@/components/layout";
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
      {/* The same order and distances as in the panel of an issue in the app. */}
      <SheetContent className="@container gap-0 *:data-[slot=sheet-close]:top-2 data-[side=right]:w-full data-[side=right]:sm:max-w-xl">
        <div className="flex h-11 shrink-0 items-center border-b px-(--gutter)">
          <SheetDescription className="font-medium text-foreground tabular-nums">
            {issue?.key ?? issueRef}
          </SheetDescription>
        </div>
        {issue ? (
          <div className="grid min-h-0 grid-cols-1 content-start gap-6 overflow-y-auto px-(--gutter) pt-6 pb-8">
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
    <dl className="grid grid-cols-1 gap-x-8 gap-y-0.5 @lg:grid-cols-2">
      {status && (
        <Property label={t("planning.public.status")}>
          <StatusIcon status={status} decorative />
          {status.name}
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
      {type && (
        <Property label={t("planning.public.type")}>
          <IssueTypeIcon type={type} decorative />
          {type.name}
        </Property>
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
      {issue.start_date && (
        <Property label={t("planning.startDate")}>{formatDay(issue.start_date)}</Property>
      )}
      {issue.due_date && (
        <Property label={t("planning.dates.due")}>{formatDay(issue.due_date)}</Property>
      )}
    </dl>
  );
}

function Property({ label, children }: { label: string; children: ReactNode }) {
  return (
    <div className="flex min-h-8 items-start gap-2">
      <dt className="w-28 shrink-0 truncate pt-1.5 text-muted-foreground" title={label}>
        {label}
      </dt>
      <dd className="flex min-h-8 min-w-0 flex-1 flex-wrap items-center gap-1.5 tabular-nums">
        {children}
      </dd>
    </div>
  );
}

function Children({ project, issue, issues, lookup }: PartProps) {
  const children = issues.filter((item) => item.parent_id === issue.id);
  if (children.length === 0) return null;
  return (
    <Section
      level={3}
      title={t("planning.public.children")}
      detail={t("planning.progress", { done: issue.child_done_count, total: issue.child_count })}
    >
      <ul>
        {children.map((child) => {
          const status = lookup.status(child);
          return (
            <li key={child.id}>
              <PublicIssueLink
                projectId={project.id}
                issueKey={child.key}
                className={innerRowClass}
              >
                {status && <StatusIcon status={status} />}
                <span className="w-16 shrink-0 truncate text-muted-foreground text-xs tabular-nums">
                  {child.key}
                </span>
                <span className="truncate">{child.title}</span>
              </PublicIssueLink>
            </li>
          );
        })}
      </ul>
    </Section>
  );
}
