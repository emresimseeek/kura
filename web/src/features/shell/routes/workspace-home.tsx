import { Link } from "@tanstack/react-router";
import { FolderKanban, Plus } from "lucide-react";
import { useState } from "react";
import { useWorkspaceAccess } from "@/api/members";
import { canManageProject, useProjects, useReorderProjects } from "@/api/projects";
import { EmptyState } from "@/components/empty-state";
import { ErrorState } from "@/components/error-state";
import { ScrollArea } from "@/components/layout";
import { ProjectIcon } from "@/components/project-icon";
import { SortableList } from "@/components/sortable-list";
import { Button } from "@/components/ui/button";
import { useToday } from "@/hooks/use-today";
import { t } from "@/i18n";
import { formatDay } from "@/lib/format";
import { cn } from "@/lib/utils";
import { CreateProjectDialog } from "../create-dialogs";
import {
  projectDoneClass,
  projectDueClass,
  projectHandleClass,
  projectKeyClass,
  projectNameClass,
  projectRecentClass,
  projectRowClass,
} from "../projects-row";
import { useWorkspace } from "../scope";
import { ProjectsScreenSkeleton } from "../skeletons";
import { TopBar } from "../top-bar";

export default function WorkspaceHome() {
  const workspace = useWorkspace();
  const access = useWorkspaceAccess(workspace);
  const today = useToday();
  const projects = useProjects(workspace.id);
  const reorder = useReorderProjects(workspace.id);
  const [creating, setCreating] = useState(false);
  const sortable = (projects.data?.length ?? 0) > 1 && projects.data?.some(canManageProject);

  const newProject = access.writeShared && (
    <Button onClick={() => setCreating(true)}>
      <Plus aria-hidden="true" />
      {t("common.project.new")}
    </Button>
  );

  if (projects.isPending) return <ProjectsScreenSkeleton />;
  return (
    <>
      <TopBar
        title={t("common.nav.projects")}
        actions={projects.data?.length ? newProject : null}
      />
      <ScrollArea tabIndex={-1} className="pb-(--gutter)">
        {projects.isError && (
          <ErrorState error={projects.error} onRetry={() => void projects.refetch()} />
        )}
        {projects.data?.length === 0 && (
          <EmptyState
            icon={FolderKanban}
            title={t("common.project.emptyTitle")}
            description={t(
              access.limited ? "common.project.emptyLimited" : "common.project.emptyDescription",
            )}
            action={newProject}
          />
        )}
        <SortableList
          items={projects.data ?? []}
          isDisabled={(project) => !canManageProject(project)}
          onMove={(id, afterId) => reorder.mutateAsync({ id, afterId })}
          className="divide-y not-empty:border-b"
          rowClassName="flex items-center hover:bg-muted/60"
        >
          {(project, handle) => {
            const overdue = project.next_due_date !== null && project.next_due_date < today;
            const due =
              project.next_due_date &&
              t(overdue ? "common.project.overdueSince" : "common.project.nextDue", {
                date: formatDay(project.next_due_date),
              });
            const done = t("common.project.progress", {
              done: project.done_count,
              total: project.issue_count,
            });
            return (
              <>
                {sortable && <span className={projectHandleClass}>{handle}</span>}
                <Link
                  to="/w/$slug/p/$projectKey"
                  params={{ slug: workspace.slug, projectKey: project.key }}
                  className={cn(projectRowClass, sortable && "pl-1")}
                >
                  <ProjectIcon project={project} />
                  <span className={projectNameClass}>
                    <span className="block truncate font-medium">{project.name}</span>
                    <span className="block truncate text-muted-foreground text-xs tabular-nums @xl:hidden">
                      {project.key}
                      {due && " · "}
                      {due && <span className={cn(overdue && "text-destructive")}>{due}</span>}
                      {" · "}
                      {done}
                    </span>
                  </span>
                  <span className={projectKeyClass}>{project.key}</span>
                  <span className={cn(projectDueClass, overdue && "text-destructive")}>{due}</span>
                  <span className={projectDoneClass}>{done}</span>
                  <span className={projectRecentClass} title={t("common.project.finishedRecently")}>
                    {t("common.project.inFourWeeks", { count: project.finished_recently })}
                  </span>
                </Link>
              </>
            );
          }}
        </SortableList>
      </ScrollArea>
      <CreateProjectDialog open={creating} onOpenChange={setCreating} />
    </>
  );
}
