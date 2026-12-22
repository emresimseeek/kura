import { useQueries, useQuery } from "@tanstack/react-query";
import { Navigate, useParams } from "@tanstack/react-router";
import { projectsQuery } from "@/api/projects";
import { spacesQuery, usePage } from "@/api/wiki";
import { useWorkspaces } from "@/api/workspaces";
import { ErrorState } from "@/components/error-state";
import { ListSkeleton } from "@/components/skeletons";
import { NotFound } from "@/features/shell/not-found";
import { t } from "@/i18n";

/** /p/$id: finds the workspace and project of a page and opens it there. */
export default function PageLinkRoute() {
  const { id = "" } = useParams({ strict: false });
  const page = usePage(id);
  const workspaces = useWorkspaces();
  const spaces = useQueries({
    queries: (workspaces.data ?? []).map((workspace) => spacesQuery(workspace.id)),
  });
  const space = spaces
    .flatMap((result) => result.data ?? [])
    .find((item) => item.id === page.data?.space_id);
  const workspace = workspaces.data?.find((item) => item.id === space?.workspace_id);
  const projects = useQuery({
    ...projectsQuery(space?.workspace_id ?? ""),
    enabled: Boolean(space?.project_id),
  });

  if (workspace && space) {
    if (space.project_id === null) {
      return (
        <Navigate
          to="/w/$slug/wiki/{-$pageId}"
          params={{ slug: workspace.slug, pageId: id }}
          replace
        />
      );
    }
    const project = projects.data?.find((item) => item.id === space.project_id);
    if (project) {
      return (
        <Navigate
          to="/w/$slug/p/$projectKey/wiki/{-$pageId}"
          params={{ slug: workspace.slug, projectKey: project.key, pageId: id }}
          replace
        />
      );
    }
  }

  const failed = [page, workspaces, ...spaces, projects].find((result) => result.isError);
  if (failed) {
    return (
      <main className="flex min-h-0 flex-1 flex-col">
        <ErrorState
          error={failed.error}
          onRetry={() => void failed.refetch()}
          missing={t("common.notFound.title")}
        />
      </main>
    );
  }
  const searching =
    page.isPending ||
    workspaces.isPending ||
    spaces.some((result) => result.isPending) ||
    (Boolean(space?.project_id) && projects.isPending);
  return searching ? (
    <ListSkeleton />
  ) : (
    <main className="flex min-h-0 flex-1 flex-col">
      <NotFound />
    </main>
  );
}
