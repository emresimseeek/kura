import { queryOptions, useMutation, useQuery, useQueryClient } from "@tanstack/react-query";
import { api } from "./client";
import { keys } from "./keys";
import { useOptimisticMutation } from "./optimistic";
import type { CreatedErrorSource, ErrorSource } from "./types";

export interface ErrorSourceInput {
  name?: string;
  enabled?: boolean;
  max_per_hour?: number;
}

export function errorSourcesQuery(projectId: string) {
  return queryOptions({
    queryKey: keys.projectErrorSources(projectId),
    queryFn: ({ signal }) =>
      api.get<ErrorSource[]>(`/projects/${projectId}/error-sources`, undefined, signal),
  });
}

export function useErrorSources(projectId: string, enabled = true) {
  return useQuery({ ...errorSourcesQuery(projectId), enabled });
}

export function useCreateErrorSource(projectId: string) {
  const queryClient = useQueryClient();
  return useMutation({
    mutationFn: (input: { name: string; max_per_hour: number; enabled: boolean }) =>
      api.post<CreatedErrorSource>(`/projects/${projectId}/error-sources`, input),
    onSuccess: () =>
      queryClient.invalidateQueries({ queryKey: keys.projectErrorSources(projectId) }),
    meta: { silent: true },
  });
}

export function useUpdateErrorSource(projectId: string) {
  return useOptimisticMutation<{ id: string; input: ErrorSourceInput }, ErrorSource>({
    scope: `error-sources:${projectId}`,
    filters: [{ queryKey: keys.projectErrorSources(projectId), exact: true }],
    mutationFn: ({ id, input }) => api.patch<ErrorSource>(`/error-sources/${id}`, input),
    fields: ({ id, input }, draft) => {
      if (
        input.enabled === undefined ||
        input.name !== undefined ||
        input.max_per_hour !== undefined
      ) {
        return;
      }
      draft.setItem<ErrorSource>(keys.projectErrorSources(projectId), id, {
        enabled: input.enabled,
      });
    },
    applyAnswer: (queryClient, updated, { input }) => {
      const enabledOnly =
        input.enabled !== undefined && input.name === undefined && input.max_per_hour === undefined;
      queryClient.setQueryData<ErrorSource[]>(keys.projectErrorSources(projectId), (old) =>
        old?.map((src) =>
          src.id === updated.id
            ? enabledOnly
              ? { ...src, enabled: updated.enabled }
              : updated
            : src,
        ),
      );
    },
    invalidate: [keys.projectErrorSources(projectId)],
  });
}

export function useDeleteErrorSource(projectId: string) {
  const queryClient = useQueryClient();
  return useMutation({
    mutationFn: (id: string) => api.delete<void>(`/error-sources/${id}`),
    onSuccess: (_data, id) => {
      queryClient.setQueryData<ErrorSource[]>(keys.projectErrorSources(projectId), (old) =>
        old ? old.filter((src) => src.id !== id) : old,
      );
    },
  });
}
