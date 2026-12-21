import { Link } from "@tanstack/react-router";
import { FolderKanban, Plus } from "lucide-react";
import { useState } from "react";
import { useProjects } from "@/api/projects";
import { EmptyState } from "@/components/empty-state";
import { ErrorState } from "@/components/error-state";
import { ProjectIcon } from "@/components/project-icon";
import { ListSkeleton } from "@/components/skeletons";
import { Button } from "@/components/ui/button";
import { t } from "@/i18n";
import { CreateProjectDialog } from "../create-dialogs";
import { useWorkspace } from "../scope";
import { TopBar } from "../top-bar";

export default function WorkspaceHome() {
  const workspace = useWorkspace();
  const projects = useProjects(workspace.id);
  const [creating, setCreating] = useState(false);

  const newProject = workspace.role !== "viewer" && (
    <Button onClick={() => setCreating(true)}>
      <Plus aria-hidden="true" />
      {t("common.project.new")}
    </Button>
  );

  return (
    <>
      <TopBar
        title={t("common.nav.projects")}
        actions={projects.data?.length ? newProject : null}
      />
      {projects.isPending && <ListSkeleton />}
      {projects.isError && (
        <ErrorState error={projects.error} onRetry={() => void projects.refetch()} />
      )}
      {projects.data?.length === 0 && (
        <EmptyState
          icon={FolderKanban}
          title={t("common.project.emptyTitle")}
          description={t("common.project.emptyDescription")}
          action={newProject}
        />
      )}
      <ul className="divide-y">
        {projects.data?.map((project) => (
          <li key={project.id}>
            <Link
              to="/w/$slug/p/$projectKey/board"
              params={{ slug: workspace.slug, projectKey: project.key }}
              className="flex h-9 items-center gap-3 rounded-none px-4 hover:bg-muted/60 focus-visible:ring-inset"
            >
              <ProjectIcon project={project} />
              <span className="truncate font-medium">{project.name}</span>
              <span className="text-muted-foreground text-xs tabular-nums">{project.key}</span>
              <span className="ml-auto shrink-0 text-muted-foreground text-xs tabular-nums max-sm:hidden">
                {t("common.project.progress", {
                  done: project.done_count,
                  total: project.issue_count,
                })}
              </span>
            </Link>
          </li>
        ))}
      </ul>
      <CreateProjectDialog open={creating} onOpenChange={setCreating} />
    </>
  );
}
