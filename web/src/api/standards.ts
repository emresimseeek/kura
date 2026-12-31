import {
  type QueryClient,
  queryOptions,
  useMutation,
  useQuery,
  useQueryClient,
} from "@tanstack/react-query";
import { api } from "./client";
import { keys } from "./keys";
import { useOptimisticMutation } from "./optimistic";
import { patchQueryData } from "./query-client";
import type {
  IncompleteCount,
  Project,
  ProjectDetail,
  ProjectStandard,
  ProjectStandardsSetting,
  StandardInput,
  Workspace,
  WorkspaceIncompleteCount,
  WorkspaceStandard,
  WorkspaceStandardInput,
} from "./types";

/** Whether issues of the project are checked: by standards, or for the dates of the workspace. */
export const checksIssues = (project: Pick<Project, "standards_enabled" | "dates_from">) =>
  project.standards_enabled || project.dates_from !== null;

/** By name. */
export function useWorkspaceStandards(workspaceId: string | undefined) {
  return useQuery({
    queryKey: keys.standards(workspaceId ?? ""),
    queryFn: ({ signal }) =>
      api.get<WorkspaceStandard[]>(`/workspaces/${workspaceId}/standards`, undefined, signal),
    enabled: workspaceId !== undefined,
  });
}

/** What holds in a project, one for each of its issue types. */
export function projectStandardsQuery(projectId: string | undefined) {
  return queryOptions({
    queryKey: keys.projectStandards(projectId ?? ""),
    queryFn: ({ signal }) =>
      api.get<ProjectStandard[]>(`/projects/${projectId}/standards`, undefined, signal),
    enabled: projectId !== undefined,
  });
}

export function useProjectStandards(projectId: string | undefined) {
  return useQuery(projectStandardsQuery(projectId));
}

/** What would be marked with standards on. Only for people who manage the workspace. */
export function useWorkspaceIncomplete(workspaceId: string, enabled: boolean) {
  return useQuery({
    queryKey: keys.incomplete(workspaceId),
    queryFn: ({ signal }) =>
      api.get<WorkspaceIncompleteCount>(
        `/workspaces/${workspaceId}/standards/incomplete`,
        undefined,
        signal,
      ),
    enabled,
    staleTime: 0,
  });
}

/** The same for one project. */
export function useProjectIncomplete(projectId: string, enabled: boolean) {
  return useQuery({
    queryKey: keys.projectIncomplete(projectId),
    queryFn: ({ signal }) =>
      api.get<IncompleteCount>(`/projects/${projectId}/standards/incomplete`, undefined, signal),
    enabled,
    staleTime: 0,
  });
}

/** A standard or a switch decides which issues and pages are marked, so all of them load again. */
function refreshMarks(queryClient: QueryClient) {
  return Promise.all(
    [["workspaces"], ["workspace"], ["project"], ["issues"], ["issue"], ["pages"], ["page"]].map(
      (queryKey) => queryClient.invalidateQueries({ queryKey }),
    ),
  );
}

/** The dialogs show the errors. */
function useStandardChange<Input, Answer>(mutationFn: (input: Input) => Promise<Answer>) {
  const queryClient = useQueryClient();
  return useMutation({
    mutationFn,
    onSuccess: () => refreshMarks(queryClient),
    meta: { silent: true },
  });
}

export function useSaveWorkspaceStandard(workspaceId: string) {
  return useStandardChange(({ id, ...input }: WorkspaceStandardInput & { id?: string }) =>
    id
      ? api.patch<WorkspaceStandard>(`/standards/${id}`, input)
      : api.post<WorkspaceStandard>(`/workspaces/${workspaceId}/standards`, input),
  );
}

export function useDeleteWorkspaceStandard() {
  return useStandardChange((id: string) => api.delete(`/standards/${id}`));
}

/** The project's own standard for one type. An empty one asks for nothing. */
export function useSaveProjectStandard(projectId: string) {
  return useStandardChange(({ typeId, ...input }: StandardInput & { typeId: string }) =>
    api.put<ProjectStandard>(`/projects/${projectId}/standards/${typeId}`, input),
  );
}

/** Removes the project's own standard, so that the one of the workspace holds again. */
export function useDeleteProjectStandard(projectId: string) {
  return useStandardChange((typeId: string) =>
    api.delete(`/projects/${projectId}/standards/${typeId}`),
  );
}

const markKeys = [
  ["workspaces"],
  ["workspace"],
  ["project"],
  ["issues"],
  ["issue"],
  ["pages"],
  ["page"],
] as const;

/** Whether new issues of a project need a start and a due date. */
export function useRequireDates(projectId: string) {
  const projectDates = (queryClient: QueryClient, required: boolean) => {
    const project = queryClient.getQueryData<ProjectDetail>(keys.project(projectId));
    const shared = Boolean(
      project &&
        queryClient
          .getQueryData<Workspace[]>(keys.workspaces)
          ?.find((workspace) => workspace.id === project.workspace_id)?.dates_from,
    );
    return {
      dates: (required
        ? shared
          ? "inherit"
          : "on"
        : shared
          ? "off"
          : "inherit") as ProjectDetail["dates"],
      dates_from: required ? (project?.dates_from ?? Date.now()) : null,
    };
  };
  return useOptimisticMutation<boolean, ProjectStandard[]>({
    scope: `project-dates:${projectId}`,
    filters: [
      { queryKey: keys.project(projectId), exact: true },
      { queryKey: keys.projectStandards(projectId), exact: true },
    ],
    mutationFn: (required) =>
      api.put<ProjectStandard[]>(`/projects/${projectId}/standards/dates`, { required }),
    fields: (required, draft, queryClient) => {
      draft.set<ProjectDetail>(keys.project(projectId), projectDates(queryClient, required));
      if (!required) {
        const items =
          queryClient.getQueryData<ProjectStandard[]>(keys.projectStandards(projectId)) ?? [];
        for (const item of items) {
          const nextFields = item.fields.filter(
            (field) => field !== "start_date" && field !== "due_date",
          );
          if (nextFields.length === item.fields.length) continue;
          draft.setAllSlots<ProjectStandard[], ProjectStandard["fields"]>(
            { queryKey: keys.projectStandards(projectId), exact: true },
            `standard:${item.type_id}:fields`,
            (old) => old.find((entry) => entry.type_id === item.type_id)?.fields,
            (old, value) => {
              const index = old.findIndex((entry) => entry.type_id === item.type_id);
              const current = old[index];
              if (!current || current.fields === value) return old;
              const copy = old.slice();
              copy[index] = { ...current, fields: value };
              return copy;
            },
            nextFields,
          );
        }
      }
    },
    applyAnswer: (queryClient, standards, required) => {
      const next = projectDates(queryClient, required);
      patchQueryData<ProjectDetail>(
        queryClient,
        keys.project(projectId),
        (old) => old && { ...old, ...next },
      );
      queryClient.setQueryData(keys.projectStandards(projectId), standards);
    },
    invalidate: markKeys,
  });
}

/** The same for every project of a workspace. */
export function useRequireDatesEverywhere(workspaceId: string) {
  return useStandardChange((dates_required: boolean) =>
    api.patch<Workspace>(`/workspaces/${workspaceId}`, { dates_required }),
  );
}

export function useSwitchWorkspaceStandards(workspaceId: string) {
  return useOptimisticMutation<boolean, Workspace>({
    scope: `workspace-standards:${workspaceId}`,
    filters: [{ queryKey: keys.workspaces, exact: true }],
    mutationFn: (standards_enabled) =>
      api.patch<Workspace>(`/workspaces/${workspaceId}`, { standards_enabled }),
    // Turning standards on opens a confirmation dialog first; turning them off saves at once.
    fields: (standards_enabled, draft) => {
      if (standards_enabled) return;
      draft.setItem<Workspace>(keys.workspaces, workspaceId, { standards_enabled: false });
    },
    applyAnswer: (queryClient, updated) => {
      patchQueryData<Workspace[]>(queryClient, keys.workspaces, (old) =>
        old?.map((workspace) => (workspace.id === updated.id ? updated : workspace)),
      );
    },
    invalidate: markKeys,
  });
}

export function useSwitchProjectStandards(projectId: string) {
  return useStandardChange((standards: ProjectStandardsSetting) =>
    api.patch<ProjectDetail>(`/projects/${projectId}`, { standards }),
  );
}
