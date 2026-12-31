import { type QueryClient, useQuery, useQueryClient } from "@tanstack/react-query";
import { Link, Navigate, useParams } from "@tanstack/react-router";
import { api, isApiError } from "@/api/client";
import { askIssue } from "@/api/issue-cache";
import { keys } from "@/api/keys";
import { projectQuery } from "@/api/projects";
import type { IssueDetail, Workspace } from "@/api/types";
import { workspacesQuery } from "@/api/workspaces";
import { ErrorState } from "@/components/error-state";
import { innerRowClass } from "@/components/layout";
import { AuthShell } from "@/features/auth/shell";
import { useDocumentTitle } from "@/hooks/use-document-title";
import { t } from "@/i18n";
import { NotFound } from "../not-found";
import { PendingScreen } from "../pending";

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
    const issue = await askIssue(queryClient, () => api.get<IssueDetail>(path, undefined, signal));
    const project = await queryClient.fetchQuery(projectQuery(issue.project_id));
    // The screen it leads to asks by the key, and does not have to load it once more.
    queryClient.setQueryData(keys.issue(issue.id), issue);
    queryClient.setQueryData(keys.issueByKey(project.workspace_id, issue.key), issue);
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
        const issue = await askIssue(queryClient, () =>
          api.get<IssueDetail>(path, { workspace_id: workspace.id }, signal),
        );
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

  if (matches.isPending) return <PendingScreen />;
  if (matches.isError) {
    return (
      <main className="flex h-full flex-col">
        <ErrorState error={matches.error} onRetry={() => void matches.refetch()} />
      </main>
    );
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
    <AuthShell
      title={t("common.issueLink.title")}
      description={t("common.issueLink.description", { key: ref.toUpperCase() })}
    >
      <ul className="divide-y border-b">
        {matches.data.map(({ issue, workspace }) => (
          <li key={issue.id}>
            <Link
              to="/w/$slug/issue/$key"
              params={{ slug: workspace.slug, key: issue.key }}
              className={innerRowClass}
            >
              <span className="min-w-0 flex-1 truncate font-medium">{issue.title}</span>
              <span className="max-w-40 shrink-0 truncate text-muted-foreground text-xs">
                {workspace.name}
              </span>
            </Link>
          </li>
        ))}
      </ul>
    </AuthShell>
  );
}
