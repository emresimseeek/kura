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
import { Actions, GroupHeader, ScrollArea } from "@/components/layout";
import { RowMenu } from "@/components/row-menu";
import { Button } from "@/components/ui/button";
import { DropdownMenuItem } from "@/components/ui/dropdown-menu";
import { openIssue } from "@/features/issues";
import { TopBar, useWorkspace } from "@/features/shell";
import { t } from "@/i18n";
import { TrashRowsSkeleton, trashRowClass } from "../skeletons";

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

const titleClass =
  "max-w-full truncate rounded-sm text-left outline-none hover:underline focus-visible:ring-2 focus-visible:ring-ring";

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

  const canPurge = [...issues, ...pages].some((entry) => entry.purge);
  const daysLeft = (deletedAt: number) =>
    Math.max(0, differenceInCalendarDays(addDays(deletedAt, keptDays), new Date()));

  return (
    <>
      <TopBar title={t("common.nav.trash")} />
      <ScrollArea tabIndex={-1} className="pb-(--gutter)">
        {trash.isPending && <TrashRowsSkeleton />}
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
                  {entries.map((entry) => {
                    const left =
                      entry.deletedAt !== null &&
                      t("planning.trash.daysLeft", { count: daysLeft(entry.deletedAt) });
                    const below =
                      entry.below > 0 &&
                      t(
                        entry.kind === "issue"
                          ? "planning.trash.subtasks"
                          : "planning.trash.subpages",
                        { count: entry.below },
                      );
                    return (
                      <li key={entry.id} className={trashRowClass}>
                        <Icon
                          aria-hidden="true"
                          className="size-4 shrink-0 text-muted-foreground"
                        />
                        {entry.key && (
                          <span className="min-w-16 shrink-0 text-muted-foreground text-xs tabular-nums @max-xl:hidden">
                            {entry.key}
                          </span>
                        )}
                        <div className="grid min-w-0 flex-1 justify-items-start">
                          {entry.kind === "issue" ? (
                            <button
                              type="button"
                              onClick={() => openIssue(entry.id)}
                              className={titleClass}
                            >
                              {entry.title}
                            </button>
                          ) : (
                            <Link to="/p/$id" params={{ id: entry.id }} className={titleClass}>
                              {entry.title}
                            </Link>
                          )}
                          <span className="text-muted-foreground text-xs tabular-nums @xl:hidden">
                            {[entry.key, below, left].filter(Boolean).join(" · ")}
                          </span>
                        </div>
                        <span className="shrink-0 text-muted-foreground text-xs tabular-nums @max-xl:hidden">
                          {[below, left].filter(Boolean).join(" · ")}
                        </span>
                        <Actions className="text-muted-foreground">
                          {entry.restore && (
                            <Button
                              variant="outline"
                              size="sm"
                              className="text-foreground"
                              pending={
                                restore.isPending &&
                                restore.variables.kind === entry.kind &&
                                restore.variables.id === entry.id
                              }
                              onClick={() => restore.mutate({ kind: entry.kind, id: entry.id })}
                            >
                              <RotateCcw aria-hidden="true" />
                              {t("planning.trash.restore")}
                            </Button>
                          )}
                          {entry.purge ? (
                            <RowMenu label={t("common.actionsFor", { name: entry.title })}>
                              <DropdownMenuItem
                                variant="destructive"
                                onSelect={() => setRemoving(entry)}
                              >
                                <Trash2 aria-hidden="true" />
                                {t("planning.trash.purge")}
                              </DropdownMenuItem>
                            </RowMenu>
                          ) : (
                            // Keeps the buttons of all rows below each other.
                            entry.restore && canPurge && <span className="size-7 [--pull:6px]" />
                          )}
                        </Actions>
                      </li>
                    );
                  })}
                </ul>
              </section>
            ),
        )}
      </ScrollArea>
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
