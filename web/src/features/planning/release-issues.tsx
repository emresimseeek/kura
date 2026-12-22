import { Plus } from "lucide-react";
import { useMemo, useState } from "react";
import { useIssues } from "@/api/issues";
import { useChangeReleaseIssues } from "@/api/planning";
import type { Release } from "@/api/types";
import { ErrorState } from "@/components/error-state";
import { Button } from "@/components/ui/button";
import { useProject } from "@/features/shell";
import { t } from "@/i18n";
import { AddIssuesDialog } from "./release-add-issues";
import { releaseIssuesQuery } from "./release-data";
import { IssueGroup } from "./release-issue-group";
import { LeftOut } from "./release-left-out";
import { ReleaseIssuesSkeleton } from "./skeletons";

/** What is in a release: open issues first, because they decide whether it can go out. */
export function ReleaseIssues({
  release,
  writable,
  first,
}: {
  release: Release;
  writable: boolean;
  /** How many issues of a group show until the others are wanted. */
  first?: number;
}) {
  const project = useProject();
  const [adding, setAdding] = useState(false);
  const list = useIssues(project.workspace_id, releaseIssuesQuery(project.id, release.id));
  // The counts of a release have the archived ones too.
  const archived = useIssues(
    project.workspace_id,
    releaseIssuesQuery(project.id, release.id, true),
    { enabled: list.data !== undefined && release.issue_count > list.data.total },
  );
  const change = useChangeReleaseIssues(project.workspace_id, project.id);
  const planned = release.state === "planned";
  // On the list only the first of each group show, and the page of the release is one step away.
  const removal = first ? "pointer" : "touch";

  const items = list.data?.items;
  const removing = change.isPending ? change.variables.remove : undefined;
  const [open, finished] = useMemo(() => {
    const place = new Map(project.statuses.map((status, index) => [status.id, index]));
    const all = [...(items ?? []), ...(archived.data?.items ?? [])]
      // On their way out, so they are gone already.
      .filter((issue) => !removing?.includes(issue.id))
      // The nearest to done first.
      .sort((a, b) => (place.get(b.status_id) ?? 0) - (place.get(a.status_id) ?? 0));
    return [
      all.filter((issue) => issue.resolved_at === null),
      all.filter((issue) => issue.resolved_at !== null),
    ];
  }, [items, archived.data, project.statuses, removing]);

  const add = writable && (
    <Button variant="ghost" size="sm" onClick={() => setAdding(true)}>
      <Plus aria-hidden="true" />
      {t("planning.release.add")}
    </Button>
  );
  const remove = writable
    ? (id: string) => change.mutate({ id: release.id, remove: [id] })
    : undefined;
  return (
    <div className="grid grid-cols-1 gap-4">
      {list.isPending && <ReleaseIssuesSkeleton />}
      {list.isError && !list.data && (
        <ErrorState error={list.error} onRetry={() => void list.refetch()} />
      )}
      {list.data && open.length > 0 && (
        <IssueGroup
          title={t("planning.release.open")}
          issues={open}
          first={first}
          actions={add}
          onRemove={remove}
          removal={removal}
        />
      )}
      {list.data && (finished.length > 0 || open.length === 0) && (
        <IssueGroup
          title={t(
            open.length > 0 || (planned && finished.length > 0)
              ? "planning.release.done"
              : "planning.release.issues",
          )}
          issues={finished}
          first={first}
          // On the page of a version that is out, its notes have said the same already.
          folded={planned ? open.length > 0 : release.notes !== ""}
          actions={open.length === 0 && add}
          empty={t("planning.release.nothingInside")}
          onRemove={remove}
          removal={removal}
        />
      )}
      {list.data && planned && writable && <LeftOut release={release} />}
      {adding && <AddIssuesDialog release={release} onClose={() => setAdding(false)} />}
    </div>
  );
}
