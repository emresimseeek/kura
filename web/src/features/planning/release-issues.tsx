import { CircleCheck, Plus, X } from "lucide-react";
import { useMemo, useState } from "react";
import { useIssueCount, useIssues } from "@/api/issues";
import { useChangeReleaseIssues } from "@/api/planning";
import type { Issue, Release, Status } from "@/api/types";
import { ErrorState } from "@/components/error-state";
import { IconButton } from "@/components/icon-button";
import { IssueTypeIcon, StatusIcon } from "@/components/issue-icons";
import { innerRowClass, Section } from "@/components/layout";
import { ListSkeleton } from "@/components/skeletons";
import { Button } from "@/components/ui/button";
import { UserAvatar } from "@/components/user-avatar";
import { type Lookup, PanelLink, useLookup } from "@/features/issues";
import { useProject } from "@/features/shell";
import { t } from "@/i18n";
import { formatNumber } from "@/lib/format";
import { cn } from "@/lib/utils";
import { AddIssuesDialog } from "./release-add-issues";
import { finishedQuery, releaseIssuesQuery } from "./release-data";
import { AddFinishedDialog } from "./release-dialogs";

/** The issues of a release by status, and the ways to add some here. */
export function ReleaseIssues({ release, writable }: { release: Release; writable: boolean }) {
  const project = useProject();
  const [open, setOpen] = useState<"add" | "finished" | null>(null);
  const close = () => setOpen(null);
  const list = useIssues(project.workspace_id, releaseIssuesQuery(project.id, release.id));
  // The counts of a release have the archived ones too.
  const archived = useIssues(
    project.workspace_id,
    releaseIssuesQuery(project.id, release.id, true),
    { enabled: list.data !== undefined && release.issue_count > list.data.total },
  );
  const planned = writable && release.state === "planned";
  const finished = useIssueCount(project.workspace_id, finishedQuery(project.id), planned).data;
  const change = useChangeReleaseIssues(project.workspace_id, project.id);
  const projects = useMemo(() => [project], [project]);
  const lookup = useLookup(project.workspace_id, projects);

  const items = list.data?.items;
  const groups = useMemo(() => {
    const byStatus = new Map<string, Issue[]>();
    for (const issue of [...(items ?? []), ...(archived.data?.items ?? [])]) {
      const group = byStatus.get(issue.status_id);
      if (group) group.push(issue);
      else byStatus.set(issue.status_id, [issue]);
    }
    return project.statuses.flatMap((status) => {
      const issues = byStatus.get(status.id);
      return issues ? [{ status, issues }] : [];
    });
  }, [items, archived.data, project.statuses]);

  const removing = change.isPending ? change.variables.remove : undefined;
  return (
    <Section
      title={t("planning.release.issues")}
      detail={formatNumber(release.issue_count)}
      actions={
        writable && (
          <Button variant="outline" size="sm" onClick={() => setOpen("add")}>
            <Plus aria-hidden="true" />
            {t("planning.release.add")}
          </Button>
        )
      }
    >
      {planned && Boolean(finished) && (
        <div className="flex flex-wrap items-center justify-between gap-x-4 gap-y-2 rounded-lg border px-3 py-2">
          <p className="flex min-w-0 items-center gap-2">
            <CircleCheck aria-hidden="true" className="size-4 shrink-0 text-muted-foreground" />
            {t("planning.release.finished", { count: finished ?? 0 })}
          </p>
          <Button variant="outline" size="sm" onClick={() => setOpen("finished")}>
            {t("planning.release.addFinished", { count: finished ?? 0 })}
          </Button>
        </div>
      )}
      {list.isPending && <ListSkeleton rows={4} />}
      {list.isError && !list.data && (
        <ErrorState error={list.error} onRetry={() => void list.refetch()} />
      )}
      {list.data && release.issue_count === 0 && groups.length === 0 && (
        <p className="text-muted-foreground">
          {t(planned ? "planning.release.noIssues" : "planning.release.nothingInside")}
        </p>
      )}
      {groups.map(({ status, issues }) => (
        <StatusGroup
          key={status.id}
          status={status}
          issues={issues}
          lookup={lookup}
          removing={removing}
          onRemove={writable ? (id) => change.mutate({ id: release.id, remove: [id] }) : undefined}
        />
      ))}
      {open === "add" && <AddIssuesDialog release={release} onClose={close} />}
      {open === "finished" && (
        <AddFinishedDialog release={release} count={finished ?? 0} onClose={close} />
      )}
    </Section>
  );
}

/** Of more issues only the first are drawn, until the rest is wanted. */
const most = 50;

function StatusGroup({
  status,
  issues,
  lookup,
  removing = [],
  onRemove,
}: {
  status: Status;
  issues: Issue[];
  lookup: Lookup;
  /** On their way out, so they are gone already. */
  removing?: string[];
  onRemove?: (id: string) => void;
}) {
  const [all, setAll] = useState(false);
  const left = issues.filter((issue) => !removing.includes(issue.id));
  if (left.length === 0) return null;
  return (
    <div>
      <h3 className="flex h-9 items-center gap-2 border-b font-medium">
        <StatusIcon status={status} decorative />
        <span className="min-w-0 truncate">{status.name}</span>
        <span className="font-normal text-muted-foreground text-xs tabular-nums">
          {formatNumber(left.length)}
        </span>
      </h3>
      <ul aria-label={status.name}>
        {(all ? left : left.slice(0, most)).map((issue) => {
          const type = lookup.type(issue);
          return (
            <li key={issue.id} className={cn(innerRowClass, "relative")}>
              {type && <IssueTypeIcon type={type} />}
              <span className="min-w-16 shrink-0 text-muted-foreground text-xs tabular-nums">
                {issue.key}
              </span>
              <PanelLink
                issueKey={issue.key}
                data-issue={issue.id}
                className="min-w-0 flex-1 truncate rounded-md outline-none after:absolute after:inset-0 after:rounded-md focus-visible:after:ring-2 focus-visible:after:ring-ring"
              >
                {issue.title}
              </PanelLink>
              <UserAvatar user={lookup.user(issue.assignee_id)} size="sm" />
              {onRemove && (
                <IconButton
                  size="icon-xs"
                  edge="end"
                  label={t("planning.release.remove", { key: issue.key })}
                  className="relative z-1 text-muted-foreground"
                  onClick={() => onRemove(issue.id)}
                >
                  <X aria-hidden="true" />
                </IconButton>
              )}
            </li>
          );
        })}
      </ul>
      {!all && left.length > most && (
        <Button
          variant="ghost"
          size="sm"
          edge="start"
          className="mt-1 text-muted-foreground"
          onClick={() => setAll(true)}
        >
          {t("planning.release.showAll", { count: left.length })}
        </Button>
      )}
    </div>
  );
}
