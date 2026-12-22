import { Link } from "@tanstack/react-router";
import { addDays, differenceInCalendarDays } from "date-fns";
import { FileText, RotateCcw, SquareCheck, Trash2 } from "lucide-react";
import { useState } from "react";
import { type TrashItem, usePurge, useRestore, useTrash } from "@/api/planning";
import { useProjects } from "@/api/projects";
import { useSpaces } from "@/api/wiki";
import { canManageWorkspace } from "@/api/workspaces";
import { ConfirmDialog } from "@/components/confirm-dialog";
import { EmptyState } from "@/components/empty-state";
import { ErrorState } from "@/components/error-state";
import { IconButton } from "@/components/icon-button";
import { GroupHeader } from "@/components/layout";
import { ListSkeleton } from "@/components/skeletons";
import { Button } from "@/components/ui/button";
import { openIssue } from "@/features/issues";
import { TopBar, useWorkspace } from "@/features/shell";
import { t } from "@/i18n";

interface Entry extends TrashItem {
  key?: string;
  title: string;
  deletedAt: number | null;
  /** How many subtasks or pages below went to the trash with it and come back with it. */
  below: number;
  restore: boolean;
  purge: boolean;
}

/** The server removes trashed items after this many days. */
const keptDays = 30;

export default function TrashRoute() {
  const workspace = useWorkspace();
  const trash = useTrash(workspace.id);
  const projects = useProjects(workspace.id, { archived: true });
  const spaces = useSpaces(workspace.id);
  const restore = useRestore(workspace.id);
  const purge = usePurge(workspace.id);
  const [removing, setRemoving] = useState<Entry | null>(null);

  /** What the caller may do with things of a project, or of the shared wiki without one. */
  const rights = (projectId: string | null | undefined) => {
    if (projectId === null) {
      return { restore: workspace.role !== "viewer", purge: canManageWorkspace(workspace) };
    }
    const access = projects.data?.find((project) => project.id === projectId)?.access;
    return { restore: access !== "read", purge: access === "manage" };
  };

  const issues: Entry[] = (trash.data?.issues ?? []).map((issue) => ({
    kind: "issue",
    id: issue.id,
    key: issue.key,
    title: issue.title,
    deletedAt: issue.deleted_at,
    below: issue.count - 1,
    ...rights(issue.project_id),
  }));
  const pages: Entry[] = (trash.data?.pages ?? []).map((page) => ({
    kind: "page",
    id: page.id,
    title: page.title,
    deletedAt: page.deleted_at,
    below: page.count - 1,
    ...rights(spaces.data?.find((space) => space.id === page.space_id)?.project_id),
  }));

  const daysLeft = (deletedAt: number) =>
    Math.max(0, differenceInCalendarDays(addDays(deletedAt, keptDays), new Date()));

  return (
    <>
      <TopBar title={t("common.nav.trash")} />
      {trash.isPending && <ListSkeleton />}
      {trash.isError && <ErrorState error={trash.error} onRetry={() => void trash.refetch()} />}
      {trash.data && issues.length + pages.length === 0 && (
        <EmptyState
          icon={Trash2}
          title={t("planning.trash.emptyTitle")}
          description={t("planning.trash.emptyDescription", { count: keptDays })}
        />
      )}
      {[
        { heading: t("planning.trash.issues"), entries: issues, Icon: SquareCheck },
        { heading: t("planning.trash.pages"), entries: pages, Icon: FileText },
      ].map(
        ({ heading, entries, Icon }) =>
          entries.length > 0 && (
            <section key={heading}>
              <GroupHeader title={heading} />
              <ul className="divide-y border-b">
                {entries.map((entry) => (
                  <li key={entry.id} className="flex min-h-9 items-center gap-2 px-(--gutter) py-1">
                    <Icon aria-hidden="true" className="size-4 shrink-0 text-muted-foreground" />
                    {entry.key ? (
                      <button
                        type="button"
                        onClick={() => openIssue(entry.id)}
                        className="flex min-w-0 gap-2 rounded-sm text-left outline-none hover:underline focus-visible:ring-2 focus-visible:ring-ring"
                      >
                        <span className="shrink-0 text-muted-foreground tabular-nums">
                          {entry.key}
                        </span>
                        <span className="truncate">{entry.title}</span>
                      </button>
                    ) : (
                      <Link
                        to="/p/$id"
                        params={{ id: entry.id }}
                        className="truncate hover:underline"
                      >
                        {entry.title}
                      </Link>
                    )}
                    {entry.below > 0 && (
                      <span className="shrink-0 text-muted-foreground text-xs">
                        {entry.kind === "issue"
                          ? t("planning.trash.subtasks", { count: entry.below })
                          : t("planning.trash.subpages", { count: entry.below })}
                      </span>
                    )}
                    <span className="ml-auto shrink-0 text-muted-foreground text-xs tabular-nums max-sm:hidden">
                      {entry.deletedAt !== null &&
                        t("planning.trash.daysLeft", { count: daysLeft(entry.deletedAt) })}
                    </span>
                    <span className="flex shrink-0 gap-1 max-sm:ml-auto">
                      {entry.restore && (
                        <Button
                          variant="outline"
                          size="sm"
                          onClick={() => restore.mutate({ kind: entry.kind, id: entry.id })}
                        >
                          <RotateCcw aria-hidden="true" />
                          {t("planning.trash.restore")}
                        </Button>
                      )}
                      {entry.purge && (
                        <IconButton
                          label={t("planning.trash.purgeNamed", { name: entry.title })}
                          onClick={() => setRemoving(entry)}
                        >
                          <Trash2 aria-hidden="true" />
                        </IconButton>
                      )}
                    </span>
                  </li>
                ))}
              </ul>
            </section>
          ),
      )}
      <ConfirmDialog
        open={removing !== null}
        onOpenChange={(open) => !open && setRemoving(null)}
        title={t("planning.trash.purgeNamed", { name: removing?.title ?? "" })}
        description={
          removing && removing.below > 0
            ? t("planning.trash.purgeTogether", { count: removing.below })
            : t("planning.trash.purgeDescription")
        }
        confirmLabel={t("planning.trash.purge")}
        onConfirm={() => removing && purge.mutateAsync({ kind: removing.kind, id: removing.id })}
      />
    </>
  );
}
