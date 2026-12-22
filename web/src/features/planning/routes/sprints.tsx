import { Link } from "@tanstack/react-router";
import { IterationCw, Pencil, Plus, Trash2 } from "lucide-react";
import { useState } from "react";
import { useDeleteSprint, useReorder, useSprints } from "@/api/planning";
import { canWriteProject } from "@/api/projects";
import type { Sprint, SprintState } from "@/api/types";
import { ConfirmDialog } from "@/components/confirm-dialog";
import { EmptyState } from "@/components/empty-state";
import { ErrorState } from "@/components/error-state";
import { IconButton } from "@/components/icon-button";
import { Actions } from "@/components/layout";
import { ListSkeleton } from "@/components/skeletons";
import { SortableList } from "@/components/sortable-list";
import { Button } from "@/components/ui/button";
import { TopBar, useProject, useWorkspace } from "@/features/shell";
import { t } from "@/i18n";
import { formatDay, formatNumber } from "@/lib/format";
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
        return (
          <section key={state} className="mb-6">
            <h2 className="border-b px-(--gutter) py-2 font-medium">
              {t(`planning.sprint.${state}`)}
            </h2>
            <SortableList
              items={group}
              disabled={!writable || state !== "planned" || group.length < 2}
              onMove={(id, afterId) => reorder.mutateAsync({ id, afterId })}
              className="divide-y border-b"
              rowClassName="flex flex-wrap items-center gap-3 px-(--gutter) py-2"
            >
              {(sprint, handle) => (
                <>
                  {handle}
                  <div className="min-w-0 flex-1 basis-56">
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
                  <IssueProgress done={sprint.done_count} total={sprint.issue_count} />
                  {writable && state !== "closed" && (
                    <Actions>
                      {state === "planned" && (
                        <Button
                          variant="outline"
                          size="sm"
                          disabled={active}
                          title={active ? t("planning.sprint.oneActive") : undefined}
                          onClick={() => setOpen({ kind: "start", sprint })}
                        >
                          {t("planning.sprint.start")}
                        </Button>
                      )}
                      {state === "active" && (
                        <Button
                          variant="outline"
                          size="sm"
                          onClick={() => setOpen({ kind: "close", sprint })}
                        >
                          {t("planning.sprint.close")}
                        </Button>
                      )}
                      <IconButton
                        label={t("planning.editNamed", { name: sprint.name })}
                        onClick={() => setOpen({ kind: "edit", sprint })}
                      >
                        <Pencil aria-hidden="true" />
                      </IconButton>
                      <IconButton
                        label={t("planning.deleteNamed", { name: sprint.name })}
                        onClick={() => setOpen({ kind: "delete", sprint })}
                      >
                        <Trash2 aria-hidden="true" />
                      </IconButton>
                    </Actions>
                  )}
                </>
              )}
            </SortableList>
          </section>
        );
      })}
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
