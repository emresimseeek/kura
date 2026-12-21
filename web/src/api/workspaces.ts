import { queryOptions, useMutation, useQuery, useQueryClient } from "@tanstack/react-query";
import { api } from "./client";
import { keys } from "./keys";
import type { Workspace, WorkspaceRole } from "./types";

export const workspacesQuery = queryOptions({
  queryKey: keys.workspaces,
  queryFn: ({ signal }) => api.get<Workspace[]>("/workspaces", undefined, signal),
});

export function useWorkspaces() {
  return useQuery(workspacesQuery);
}

/** Owners and admins change members, labels, templates and projects. */
export function canManageWorkspace(workspace: { role: WorkspaceRole }): boolean {
  return workspace.role === "owner" || workspace.role === "admin";
}

export interface WorkspaceInput {
  name?: string;
  slug?: string;
  description?: string;
}

/** The form shows the error itself, so there is no toast. */
export function useCreateWorkspace() {
  const queryClient = useQueryClient();
  return useMutation({
    mutationFn: (input: { name: string; slug?: string }) =>
      api.post<Workspace>("/workspaces", input),
    onSuccess: () => queryClient.invalidateQueries({ queryKey: keys.workspaces }),
    meta: { silent: true },
  });
}

export function useUpdateWorkspace(id: string) {
  const queryClient = useQueryClient();
  return useMutation({
    mutationFn: (input: WorkspaceInput) => api.patch<Workspace>(`/workspaces/${id}`, input),
    onSuccess: () => queryClient.invalidateQueries({ queryKey: keys.workspaces }),
  });
}

export function useDeleteWorkspace() {
  const queryClient = useQueryClient();
  return useMutation({
    mutationFn: (id: string) => api.delete(`/workspaces/${id}`),
    onSuccess: () => queryClient.invalidateQueries({ queryKey: keys.workspaces }),
  });
}
