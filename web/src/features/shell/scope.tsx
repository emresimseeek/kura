import { useQuery } from "@tanstack/react-query";
import { useParams } from "@tanstack/react-router";
import { createContext, type ReactNode, use, useEffect } from "react";
import { projectsQuery, useProjectDetail, useProjects } from "@/api/projects";
import type { Project, ProjectDetail, Workspace } from "@/api/types";
import { useWorkspaces, workspacesQuery } from "@/api/workspaces";
import { ErrorState } from "@/components/error-state";
import { t } from "@/i18n";
import { persisted } from "@/lib/persisted";
import { NotFound } from "./not-found";
import { PendingScreen } from "./pending";

export const WorkspaceContext = createContext<Workspace | null>(null);
export const ProjectContext = createContext<ProjectDetail | null>(null);

/** The slug of the workspace that was open last. */
export const lastWorkspace = persisted("workspace", "");

/** The workspace in the address. Works on every route below /w/$slug and /settings/w/$slug. */
export function useWorkspace(): Workspace {
  const workspace = use(WorkspaceContext);
  if (!workspace) throw new Error("useWorkspace needs a route below /w/$slug");
  return workspace;
}

/** The project in the address, with statuses, types and fields. */
export function useProject(): ProjectDetail {
  const project = use(ProjectContext);
  if (!project) throw new Error("useProject needs a route below /p/$projectKey");
  return project;
}

/** For screens that exist with and without a project, such as the wiki. */
export function useOptionalProject(): ProjectDetail | null {
  return use(ProjectContext);
}

/** The workspace in the address as soon as it is known. For skeletons. */
export function useKnownWorkspace(): Workspace | undefined {
  const { slug } = useParams({ strict: false });
  const workspaces = useQuery({ ...workspacesQuery, enabled: slug !== undefined });
  return workspaces.data?.find((item) => item.slug === slug);
}

/**
 * What is known of the project in the address while it loads: at first nothing, then its entry in
 * the list of projects. For skeletons. A screen has useProject.
 */
export function useKnownProject(): Project | undefined {
  const project = use(ProjectContext);
  const { projectKey, key } = useParams({ strict: false });
  const workspace = useKnownWorkspace();
  const projects = useQuery({
    ...projectsQuery(workspace?.id ?? ""),
    enabled: workspace !== undefined,
  });
  // The key of an issue starts with that of its project.
  const wanted = projectKey ?? key?.replace(/-\d+$/, "").toUpperCase();
  return project ?? projects.data?.find((item) => item.key === wanted);
}

/** Loads the workspace named in the address before its children render. */
export function WorkspaceScope({ children }: { children: ReactNode }) {
  const { slug } = useParams({ strict: false });
  const workspaces = useWorkspaces();
  const workspace = workspaces.data?.find((item) => item.slug === slug);
  const openSlug = workspace?.slug;

  useEffect(() => {
    if (openSlug) lastWorkspace.set(openSlug);
  }, [openSlug]);

  if (workspace) return <WorkspaceContext value={workspace}>{children}</WorkspaceContext>;
  if (workspaces.isPending) return <PendingScreen />;
  if (workspaces.isError) {
    return <ErrorState error={workspaces.error} onRetry={() => void workspaces.refetch()} />;
  }
  return <NotFound />;
}

/** Loads the project named in the address before its children render. */
export function ProjectScope({ children }: { children: ReactNode }) {
  const { projectKey = "" } = useParams({ strict: false });
  const workspace = useWorkspace();
  const projects = useProjects(workspace.id, { archived: true });
  const id = projects.data?.find((item) => item.key === projectKey)?.id;
  const detail = useProjectDetail(id);

  if (detail.data) return <ProjectContext value={detail.data}>{children}</ProjectContext>;
  const failed = projects.isError ? projects : detail.isError ? detail : null;
  if (failed) {
    return (
      <ErrorState
        error={failed.error}
        onRetry={() => void failed.refetch()}
        missing={t("planning.public.missingTitle")}
      />
    );
  }
  if (projects.data && !id) return <NotFound />;
  return <PendingScreen />;
}
