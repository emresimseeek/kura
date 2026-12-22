import { queryOptions, useMutation, useQuery, useQueryClient } from "@tanstack/react-query";
import { useAccount } from "./account";
import { api } from "./client";
import { useInstance } from "./instance";
import { keys } from "./keys";
import { dropVanished } from "./query-client";
import type { Workspace, WorkspaceRole } from "./types";

export const workspacesQuery = queryOptions({
  queryKey: keys.workspaces,
  queryFn: async ({ client, queryKey, signal }) => {
    const workspaces = await api.get<Workspace[]>("/workspaces", undefined, signal);
    dropVanished(client, queryKey, workspaces);
    return workspaces;
  },
});

export function useWorkspaces() {
  return useQuery(workspacesQuery);
}

/** Owners and admins change the settings, members and invitations, and manage every project. */
export function canManageWorkspace(workspace: { role: WorkspaceRole }): boolean {
  return workspace.role === "owner" || workspace.role === "admin";
}

/** Everyone but viewers. A project can still give someone less, see its access. */
export function canWriteWorkspace(workspace: { role: WorkspaceRole }): boolean {
  return workspace.role !== "viewer";
}

/** False when only administrators may create workspaces. */
export function useCanCreateWorkspace(): boolean {
  const account = useAccount();
  const { data } = useInstance();
  return account.is_admin || data?.workspace_creation === "everyone";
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

/** Immediate and permanent. */
export function useDeleteWorkspace() {
  const queryClient = useQueryClient();
  return useMutation({
    mutationFn: (id: string) => api.delete(`/workspaces/${id}`),
    onSuccess: () => queryClient.invalidateQueries({ queryKey: keys.workspaces }),
  });
}
