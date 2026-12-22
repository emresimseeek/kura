import { Link } from "@tanstack/react-router";
import { IterationCw, Pencil, Plus, Trash2 } from "lucide-react";
import { useId, useState } from "react";
import { useDeleteSprint, useReorder, useSprints } from "@/api/planning";
import { canWriteProject } from "@/api/projects";
import type { Sprint, SprintState } from "@/api/types";
import { ConfirmDialog } from "@/components/confirm-dialog";
import { EmptyState } from "@/components/empty-state";
import { ErrorState } from "@/components/error-state";
import { Actions, GroupHeader, ScrollArea } from "@/components/layout";
import { RowMenu } from "@/components/row-menu";
import { ListSkeleton } from "@/components/skeletons";
import { SortableList } from "@/components/sortable-list";
import { Button } from "@/components/ui/button";
import { DropdownMenuItem, DropdownMenuSeparator } from "@/components/ui/dropdown-menu";
import { TopBar, useProject, useWorkspace } from "@/features/shell";
import { t } from "@/i18n";
import { formatDay, formatNumber } from "@/lib/format";
import { cn } from "@/lib/utils";
import { IssueProgress } from "../progress";
import { CloseSprintDialog, SprintDialog } from "../sprint-dialogs";

const order: SprintState[] = ["active", "planned", "closed"];

type Open =
  | { kind: "create" }
  | { kind: "edit" | "start" | "close" | "delete"; sprint: Sprint }
  | null;

export default function SprintsRoute() {
  const workspace = useWorkspace();
  const project = useProject();
  const sprints = useSprints(project.id);
  const remove = useDeleteSprint(workspace.id, project.id);
  const reorder = useReorder(workspace.id, project.id, "sprints");
  const [open, setOpen] = useState<Open>(null);
  const blockedId = useId();
  const writable = canWriteProject(project);
  const close = () => setOpen(null);
  const scope = { workspaceId: workspace.id, projectId: project.id, onClose: close };
  const list = sprints.data ?? [];
  const active = list.some((sprint) => sprint.state === "active");

  const create = writable && project.sprints_enabled && (
    <Button onClick={() => setOpen({ kind: "create" })}>
      <Plus aria-hidden="true" />
      {t("planning.sprint.create")}
    </Button>
  );

  return (
    <>
      <TopBar title={t("common.nav.sprints")} actions={list.length > 0 ? create : null} />
      <ScrollArea tabIndex={-1} className="pb-(--gutter)">
        {sprints.isPending && <ListSkeleton rows={4} />}
        {sprints.isError && (
          <ErrorState error={sprints.error} onRetry={() => void sprints.refetch()} />
        )}
        {sprints.data?.length === 0 && (
          <EmptyState
            icon={IterationCw}
            title={t("planning.sprint.emptyTitle")}
            description={
              project.sprints_enabled
                ? t("planning.sprint.emptyDescription")
                : t("planning.sprint.off")
            }
            action={
              create ||
              (project.access === "manage" && (
                <Button variant="outline" asChild>
                  <Link
                    to="/settings/w/$slug/p/$projectKey/sprints"
                    params={{ slug: workspace.slug, projectKey: project.key }}
                  >
                    {t("planning.sprint.settings")}
                  </Link>
                </Button>
              ))
            }
          />
        )}
        {order.map((state) => {
          const group = list.filter((sprint) => sprint.state === state);
          if (group.length === 0) return null;
          // The newest of the closed sprints is the one people look for.
          if (state === "closed") group.sort((a, b) => (b.closed_at ?? 0) - (a.closed_at ?? 0));
          const blocked = state === "planned" && active && writable;
          return (
            <section key={state}>
              <GroupHeader
                title={t(`planning.sprint.${state}`)}
                facts={
                  <>
                    <span>{formatNumber(group.length)}</span>
                    {blocked && (
                      <span id={blockedId} className="max-w-[calc(100cqw-8rem)] truncate">
                        {t("planning.sprint.oneActive")}
                      </span>
                    )}
                  </>
                }
              />
              <SortableList
                items={group}
                disabled={!writable || state !== "planned" || group.length < 2}
                onMove={(id, afterId) => reorder.mutateAsync({ id, afterId })}
                className="divide-y border-b"
                rowClassName={cn(
                  "grid grid-cols-[minmax(0,1fr)_auto_auto] items-center gap-x-3 gap-y-2 px-(--gutter) py-2",
                  // The columns keep their place in rows that have nothing to do in them.
                  writable
                    ? "@xl:grid-cols-[minmax(0,1fr)_auto_8rem_1.75rem] @xl:gap-x-4"
                    : "@xl:grid-cols-[minmax(0,1fr)_auto] @xl:gap-x-4",
                )}
              >
                {(sprint, handle) => (
                  <>
                    <div className="flex min-w-0 items-center gap-2 @max-xl:col-span-2">
                      {handle ?? (
                        <IterationCw
                          aria-hidden="true"
                          className="size-4 shrink-0 text-muted-foreground"
                        />
                      )}
                      <SprintText sprint={sprint} />
                    </div>
                    <div className="@max-xl:row-start-2 @max-xl:pl-6">
                      <IssueProgress done={sprint.done_count} total={sprint.issue_count} />
                    </div>
                    {writable && state !== "closed" && (
                      <>
                        <Button
                          variant="outline"
                          size="sm"
                          className="justify-self-end @max-xl:col-span-2 @max-xl:row-start-2"
                          disabled={state === "planned" && active}
                          aria-describedby={blocked ? blockedId : undefined}
                          onClick={() =>
                            setOpen({ kind: state === "planned" ? "start" : "close", sprint })
                          }
                        >
                          {t(
                            state === "planned" ? "planning.sprint.start" : "planning.sprint.close",
                          )}
                        </Button>
                        <Actions className="@max-xl:col-start-3 @max-xl:row-start-1">
                          <RowMenu label={t("common.actionsFor", { name: sprint.name })}>
                            <DropdownMenuItem onSelect={() => setOpen({ kind: "edit", sprint })}>
                              <Pencil aria-hidden="true" />
                              {t("common.edit")}
                            </DropdownMenuItem>
                            <DropdownMenuSeparator />
                            <DropdownMenuItem
                              variant="destructive"
                              onSelect={() => setOpen({ kind: "delete", sprint })}
                            >
                              <Trash2 aria-hidden="true" />
                              {t("common.delete")}
                            </DropdownMenuItem>
                          </RowMenu>
                        </Actions>
                      </>
                    )}
                  </>
                )}
              </SortableList>
            </section>
          );
        })}
      </ScrollArea>
      {open?.kind === "create" && <SprintDialog sprint={null} {...scope} />}
      {(open?.kind === "edit" || open?.kind === "start") && (
        <SprintDialog sprint={open.sprint} start={open.kind === "start"} {...scope} />
      )}
      {open?.kind === "close" && (
        <CloseSprintDialog
          sprint={open.sprint}
          planned={list.filter((sprint) => sprint.state === "planned")}
          {...scope}
        />
      )}
      {open?.kind === "delete" && (
        <ConfirmDialog
          open
          onOpenChange={(next) => !next && close()}
          title={t("planning.deleteNamed", { name: open.sprint.name })}
          description={t("planning.sprint.deleteDescription")}
          confirmLabel={t("common.delete")}
          onConfirm={() => remove.mutateAsync(open.sprint.id)}
        />
      )}
    </>
  );
}

function SprintText({ sprint }: { sprint: Sprint }) {
  return (
    <div className="min-w-0">
      <p className="truncate font-medium">{sprint.name}</p>
      {sprint.goal && (
        <p className="max-w-prose break-words text-muted-foreground">{sprint.goal}</p>
      )}
      <p className="text-muted-foreground text-xs tabular-nums">
        {sprint.start_date && sprint.end_date
          ? `${formatDay(sprint.start_date)} – ${formatDay(sprint.end_date)}`
          : t("planning.sprint.noDates")}
        {sprint.points > 0 &&
          ` · ${t("planning.sprint.points", {
            done: formatNumber(sprint.done_points),
            total: formatNumber(sprint.points),
          })}`}
      </p>
    </div>
  );
}
