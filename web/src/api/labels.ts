import { queryOptions, useMutation, useQuery, useQueryClient } from "@tanstack/react-query";
import { api } from "./client";
import { keys } from "./keys";
import type { Color, Label } from "./types";

export function labelsQuery(workspaceId: string) {
  return queryOptions({
    queryKey: keys.labels(workspaceId),
    queryFn: ({ signal }) =>
      api.get<Label[]>(`/workspaces/${workspaceId}/labels`, undefined, signal),
  });
}

export function useLabels(workspaceId: string) {
  return useQuery(labelsQuery(workspaceId));
}

export function useCreateLabel(workspaceId: string) {
  const queryClient = useQueryClient();
  return useMutation({
    mutationFn: (input: { name: string; color: Color }) =>
      api.post<Label>(`/workspaces/${workspaceId}/labels`, input),
    onSuccess: () => queryClient.invalidateQueries({ queryKey: keys.labels(workspaceId) }),
  });
}

export function useUpdateLabel(workspaceId: string) {
  const queryClient = useQueryClient();
  return useMutation({
    mutationFn: ({ id, ...input }: { id: string; name?: string; color?: Color }) =>
      api.patch<Label>(`/labels/${id}`, input),
    onSuccess: () => queryClient.invalidateQueries({ queryKey: keys.labels(workspaceId) }),
  });
}

/** Takes the label off every issue and page too. Needs the right to manage the workspace. */
export function useDeleteLabel(workspaceId: string) {
  const queryClient = useQueryClient();
  return useMutation({
    mutationFn: (id: string) => api.delete(`/labels/${id}`),
    onSuccess: () =>
      Promise.all([
        queryClient.invalidateQueries({ queryKey: keys.labels(workspaceId) }),
        queryClient.invalidateQueries({ queryKey: keys.issues(workspaceId) }),
        queryClient.invalidateQueries({ queryKey: ["issue"] }),
        queryClient.invalidateQueries({ queryKey: ["page"] }),
      ]),
  });
}
