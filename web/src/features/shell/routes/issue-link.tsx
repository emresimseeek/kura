import { type QueryClient, useQuery, useQueryClient } from "@tanstack/react-query";
import { Link, Navigate, useParams } from "@tanstack/react-router";
import { api, isApiError } from "@/api/client";
import { projectQuery } from "@/api/projects";
import type { IssueDetail, Workspace } from "@/api/types";
import { workspacesQuery } from "@/api/workspaces";
import { ErrorState } from "@/components/error-state";
import { TextSkeleton } from "@/components/skeletons";
import { useDocumentTitle } from "@/hooks/use-document-title";
import { t } from "@/i18n";
import { NotFound } from "../not-found";

interface Match {
  issue: IssueDetail;
  workspace: Workspace;
}

/** Usually one. A key that several workspaces use gives one for each of them. */
async function findIssue(
  queryClient: QueryClient,
  ref: string,
  signal: AbortSignal,
): Promise<Match[]> {
  const path = `/issues/${encodeURIComponent(ref)}`;
  const workspaces = await queryClient.fetchQuery(workspacesQuery);
  try {
    const issue = await api.get<IssueDetail>(path, undefined, signal);
    const project = await queryClient.fetchQuery(projectQuery(issue.project_id));
    return workspaces
      .filter((workspace) => workspace.id === project.workspace_id)
      .map((workspace) => ({ issue, workspace }));
  } catch (error) {
    if (isApiError(error, "not_found")) return [];
    if (!isApiError(error, "ambiguous")) throw error;
  }
  const matches = await Promise.all(
    workspaces.map(async (workspace) => {
      try {
        const issue = await api.get<IssueDetail>(path, { workspace_id: workspace.id }, signal);
        return { issue, workspace };
      } catch (error) {
        if (isApiError(error, "not_found")) return null;
        throw error;
      }
    }),
  );
  return matches.filter((match) => match !== null);
}

/** /i/$ref: opens an issue by its ID or key in the workspace it belongs to. */
export default function IssueLinkRoute() {
  const { ref = "" } = useParams({ strict: false });
  const queryClient = useQueryClient();
  const matches = useQuery({
    queryKey: ["issue", ref, "link"],
    queryFn: ({ signal }) => findIssue(queryClient, ref, signal),
  });
  useDocumentTitle(ref);

  if (matches.isPending) return <TextSkeleton />;
  if (matches.isError) {
    return <ErrorState error={matches.error} onRetry={() => void matches.refetch()} />;
  }
  const [first, ...others] = matches.data;
  if (!first) return <NotFound />;
  if (others.length === 0) {
    return (
      <Navigate
        to="/w/$slug/issue/$key"
        params={{ slug: first.workspace.slug, key: first.issue.key }}
        replace
      />
    );
  }

  return (
    <main className="mx-auto max-w-lg px-(--gutter) py-20">
      <h1 className="font-semibold text-lg tracking-tight">{t("common.issueLink.title")}</h1>
      <p className="mt-1 text-muted-foreground">
        {t("common.issueLink.description", { key: ref.toUpperCase() })}
      </p>
      <ul className="mt-4 divide-y border-y">
        {matches.data.map(({ issue, workspace }) => (
          <li key={issue.id}>
            <Link
              to="/w/$slug/issue/$key"
              params={{ slug: workspace.slug, key: issue.key }}
              className="flex h-9 items-center gap-3 rounded-none px-2 hover:bg-muted/60 focus-visible:ring-inset active:bg-muted"
            >
              <span className="min-w-0 flex-1 truncate font-medium">{issue.title}</span>
              <span className="max-w-40 shrink-0 truncate text-muted-foreground text-xs">
                {workspace.name}
              </span>
            </Link>
          </li>
        ))}
      </ul>
    </main>
  );
}
