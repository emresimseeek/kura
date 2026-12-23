import { type QueryClient, useQuery, useQueryClient } from "@tanstack/react-query";
import { Navigate, useNavigate, useParams, useSearch } from "@tanstack/react-router";
import { useEffect, useRef } from "react";
import { useAccount } from "@/api/account";
import { issueTemplatesQuery } from "@/api/issue-templates";
import { labelsQuery } from "@/api/labels";
import { membersQuery } from "@/api/members";
import { canWriteProject, projectQuery, projectsQuery } from "@/api/projects";
import type { Project } from "@/api/types";
import { workspacesQuery } from "@/api/workspaces";
import { ErrorState } from "@/components/error-state";
import { lastWorkspace, useWorkspace } from "@/features/shell";
import { PendingScreen } from "@/features/shell/pending";
import { useDocumentTitle } from "@/hooks/use-document-title";
import { t } from "@/i18n";
import { lastProject, type NewIssueOptions, openNewIssue } from "../new-issue";
import { fillFromLink, findProject } from "../new-issue-from-link";
import { type NewIssueLink, parseNewIssueLink } from "../new-link";

const writable = (projects: Project[]) =>
  projects.filter((project) => project.archived_at === null && canWriteProject(project));

/** The last workspace in which the project exists, or the last one. Null without any. */
async function findWorkspace(queryClient: QueryClient, ref: string | undefined) {
  const all = await queryClient.fetchQuery(workspacesQuery);
  const isLast = (slug: string) => slug === lastWorkspace.get();
  const workspaces = [
    ...all.filter(({ slug }) => isLast(slug)),
    ...all.filter(({ slug }) => !isLast(slug)),
  ];
  for (const workspace of ref ? workspaces : []) {
    const projects = await queryClient.fetchQuery(projectsQuery(workspace.id));
    if (findProject(writable(projects), ref ?? "")) return workspace.slug;
  }
  return workspaces[0]?.slug ?? null;
}

interface Filled {
  options: NewIssueOptions;
  /** The key of the project whose issues stand behind the form. */
  behind: string | undefined;
}

async function fill(
  queryClient: QueryClient,
  workspaceId: string,
  me: string,
  link: NewIssueLink,
): Promise<Filled> {
  const projects = writable(await queryClient.fetchQuery(projectsQuery(workspaceId)));
  const named = link.project ? findProject(projects, link.project) : undefined;
  const { id } = named ?? findProject(projects, lastProject.get()) ?? projects[0] ?? {};
  const [project, labels, members, templates] = await Promise.all([
    id ? queryClient.fetchQuery(projectQuery(id)) : undefined,
    link.labels ? queryClient.fetchQuery(labelsQuery(workspaceId)) : [],
    link.assignee ? queryClient.fetchQuery(membersQuery(workspaceId)) : [],
    link.template && id ? queryClient.fetchQuery(issueTemplatesQuery(id)) : [],
  ]);
  const unknownProject = link.project !== undefined && !named;
  const place = { project, unknownProject, labels, members, templates, me };
  return { options: fillFromLink(link, place), behind: named?.key };
}

const useLink = () => parseNewIssueLink(useSearch({ strict: false }));

/** /new and /w/$slug/new: the form for a new issue, filled from the address. It creates nothing. */
export default function NewIssueLinkRoute() {
  const { slug } = useParams({ strict: false });
  useDocumentTitle(t("issues.create.title"));
  return slug ? <OpenForm /> : <ChooseWorkspace />;
}

function ChooseWorkspace() {
  const queryClient = useQueryClient();
  const link = useLink();
  const found = useQuery({
    queryKey: ["new-issue-link", link.project ?? ""],
    queryFn: () => findWorkspace(queryClient, link.project),
    gcTime: 0,
  });
  if (found.isError) return <Failed error={found.error} onRetry={() => void found.refetch()} />;
  if (found.data === undefined) return <PendingScreen />;
  if (found.data === null) return <Navigate to="/" replace />;
  return <Navigate to="/w/$slug/new" params={{ slug: found.data }} search={link} replace />;
}

function OpenForm() {
  const workspace = useWorkspace();
  const account = useAccount();
  const queryClient = useQueryClient();
  const navigate = useNavigate();
  const link = useLink();
  const filled = useQuery({
    queryKey: ["new-issue-link", workspace.id, link],
    queryFn: () => fill(queryClient, workspace.id, account.id, link),
    gcTime: 0,
    // Its answer opens the form, which must not happen again.
    staleTime: Number.POSITIVE_INFINITY,
  });
  const opened = useRef(false);
  useEffect(() => {
    if (!filled.data || opened.current) return;
    opened.current = true;
    const { options, behind } = filled.data;
    void openNewIssue(options);
    // The values leave the address, so that loading again or going back does not open it twice.
    const { slug } = workspace;
    if (behind) {
      const params = { slug, projectKey: behind };
      void navigate({ to: "/w/$slug/p/$projectKey/list", params, search: {}, replace: true });
    } else {
      void navigate({ to: "/w/$slug", params: { slug }, search: {}, replace: true });
    }
  }, [filled.data, navigate, workspace]);
  if (filled.isError) return <Failed error={filled.error} onRetry={() => void filled.refetch()} />;
  return <PendingScreen />;
}

function Failed({ error, onRetry }: { error: unknown; onRetry: () => void }) {
  return (
    <main className="flex h-full flex-col">
      <ErrorState error={error} onRetry={onRetry} />
    </main>
  );
}
