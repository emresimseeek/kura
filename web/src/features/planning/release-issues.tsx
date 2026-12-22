import { Plus } from "lucide-react";
import { useMemo, useState } from "react";
import { toast } from "sonner";
import { useIssues } from "@/api/issues";
import { useChangeReleaseIssues, useMoveReleaseIssues } from "@/api/planning";
import type { Issue, Release } from "@/api/types";
import { ErrorState } from "@/components/error-state";
import { Button } from "@/components/ui/button";
import { useProject } from "@/features/shell";
import { issueGroup, issueLink, useFocusNext } from "@/hooks/use-focus-next";
import { t } from "@/i18n";
import { AddIssuesDialog } from "./release-add-issues";
import { CodeError, CodeFacts, CodeGroups, codeFact, useCode } from "./release-code-list";
import { nextRelease, releaseIssuesQuery } from "./release-data";
import { shortName } from "./release-head";
import { IssueGroup } from "./release-issue-group";
import { LeftOut } from "./release-left-out";
import { ReleaseIssuesSkeleton } from "./skeletons";

/** What is in a release: open issues first, because they decide whether it can go out. */
export function ReleaseIssues({
  release,
  releases,
  writable,
  first,
}: {
  release: Release;
  /** All of the project. */
  releases: Release[];
  writable: boolean;
  /** How many issues of a group show until the others are wanted. */
  first?: number;
}) {
  const project = useProject();
  const [adding, setAdding] = useState(false);
  const focusNext = useFocusNext();
  const list = useIssues(project.workspace_id, releaseIssuesQuery(project.id, release.id));
  // The counts of a release have the archived ones too.
  const archived = useIssues(
    project.workspace_id,
    releaseIssuesQuery(project.id, release.id, true),
    { enabled: list.data !== undefined && release.issue_count > list.data.total },
  );
  const change = useChangeReleaseIssues(project.workspace_id, project.id);
  const planned = release.state === "planned";
  const code = useCode(release, planned && writable);
  const { known } = code;
  const fact = known && ((issue: Issue) => codeFact(known, issue, releases));
  const loading = list.isPending || code.waiting;
  // On the list only the first of each group show, and the page of the release is one step away.
  const removal = first ? "pointer" : "touch";

  const items = list.data?.items;
  // On their way out, so they are gone already. There can be several at once.
  const [removing, setRemoving] = useState<readonly string[]>([]);
  const [open, finished] = useMemo(() => {
    const place = new Map(project.statuses.map((status, index) => [status.id, index]));
    const all = [...(items ?? []), ...(archived.data?.items ?? [])]
      .filter((issue) => !removing.includes(issue.id))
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
  const remove = (group: Issue[]) =>
    writable
      ? (id: string) => {
          setRemoving((before) => [...before, id]);
          void change
            .mutateAsync({ id: release.id, remove: [id] })
            .catch(() => {})
            .finally(() => setRemoving((before) => before.filter((other) => other !== id)));
          const at = group.findIndex((issue) => issue.id === id);
          const next = group[at + 1] ?? group[at - 1];
          focusNext(...(next ? [issueLink(next.id)] : []), issueGroup);
        }
      : undefined;
  const name = `releases.${first ? "list" : "page"}.${release.id}`;
  const close = () => {
    setAdding(false);
    // With the first open issues the button that opened the dialog has moved to their group.
    focusNext(issueGroup);
  };
  return (
    <div className="grid grid-cols-1 gap-4">
      {loading && !list.isError && <ReleaseIssuesSkeleton />}
      {list.isError && !list.data && (
        <ErrorState error={list.error} onRetry={() => void list.refetch()} />
      )}
      {!loading && list.data && open.length > 0 && (
        <IssueGroup
          name={`${name}.open`}
          title={t("planning.release.open")}
          issues={open}
          first={first}
          fact={fact}
          actions={
            <>
              {writable && release.state === "released" && release.git && (
                <MoveOpen release={release} releases={releases} ids={open.map(({ id }) => id)} />
              )}
              {add}
            </>
          }
          onRemove={remove(open)}
          removal={removal}
        />
      )}
      {!loading && list.data && (finished.length > 0 || open.length === 0) && (
        <IssueGroup
          name={`${name}.finished`}
          title={t(
            open.length > 0 || (planned && finished.length > 0)
              ? "planning.release.done"
              : "planning.release.issues",
          )}
          issues={finished}
          first={first}
          // On the page of a version that is out, its notes have said the same already.
          folded={planned ? open.length > 0 : release.notes !== ""}
          fact={fact}
          actions={open.length === 0 && add}
          empty={t("planning.release.nothingInside")}
          onRemove={remove(finished)}
          removal={removal}
        />
      )}
      {!loading && list.data && planned && writable && <LeftOut release={release} />}
      {!loading && known && (
        <CodeGroups
          known={known}
          name={name}
          first={first}
          // The list of versions has only one line for it, and a version that is out has told it.
          folded={first !== undefined || (!planned && release.notes !== "")}
          writable={writable}
        />
      )}
      {!loading && known && <CodeFacts code={known.code} />}
      {!loading && code.error !== null && (
        <CodeError error={code.error} retrying={code.retrying} onRetry={code.retry} />
      )}
      {adding && <AddIssuesDialog release={release} onClose={close} />}
    </div>
  );
}

/**
 * GitHub can publish a version while issues in it are open. They stay until somebody sends them on
 * to the next one.
 */
function MoveOpen({
  release,
  releases,
  ids,
}: {
  release: Release;
  releases: Release[];
  ids: string[];
}) {
  const project = useProject();
  const move = useMoveReleaseIssues(project.workspace_id, project.id);
  const next = nextRelease(releases);
  if (!next) return null;
  return (
    <Button
      variant="ghost"
      size="sm"
      pending={move.isPending}
      aria-label={t("planning.release.moveOpenNamed", { count: ids.length, name: next.name })}
      onClick={() =>
        move.mutate(
          { from: release.id, to: next.id, ids },
          {
            onSuccess: () =>
              toast.success(
                t("planning.release.openMoved", { count: ids.length, name: next.name }),
              ),
          },
        )
      }
    >
      {t("planning.release.moveOpen", {
        name: shortName(next.name) || t("planning.release.nextWord"),
      })}
    </Button>
  );
}
