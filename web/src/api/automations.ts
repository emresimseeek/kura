import {
  queryOptions,
  useInfiniteQuery,
  useMutation,
  useQuery,
  useQueryClient,
} from "@tanstack/react-query";
import { api } from "./client";
import { keys } from "./keys";
import { patchQueryData } from "./query-client";
import type {
  Automation,
  AutomationInput,
  AutomationRun,
  AutomationRunState,
  AutomationTrial,
  AutomationTryInput,
} from "./types";

const runsPage = 50;

export function automationsQuery(projectId: string) {
  return queryOptions({
    queryKey: keys.automations(projectId),
    queryFn: ({ signal }) =>
      api.get<Automation[]>(`/projects/${projectId}/automations`, undefined, signal),
  });
}

export function useAutomations(projectId: string) {
  return useQuery(automationsQuery(projectId));
}

export function automationQuery(projectId: string, automationId: string) {
  return queryOptions({
    queryKey: keys.automation(projectId, automationId),
    queryFn: ({ signal }) =>
      api.get<Automation>(`/projects/${projectId}/automations/${automationId}`, undefined, signal),
  });
}

export function useAutomation(projectId: string, automationId: string) {
  return useQuery(automationQuery(projectId, automationId));
}

export function useCreateAutomation(projectId: string) {
  const queryClient = useQueryClient();
  return useMutation({
    mutationFn: (input: AutomationInput) =>
      api.post<Automation>(`/projects/${projectId}/automations`, input),
    onSuccess: (created) => {
      patchQueryData<Automation[]>(queryClient, keys.automations(projectId), (old) =>
        old ? [...old, created] : [created],
      );
      void queryClient.invalidateQueries({ queryKey: keys.automations(projectId) });
    },
    meta: { silent: true },
  });
}

export function useUpdateAutomation(projectId: string) {
  const queryClient = useQueryClient();
  return useMutation({
    mutationFn: ({ id, input }: { id: string; input: AutomationInput }) =>
      api.patch<Automation>(`/projects/${projectId}/automations/${id}`, input),
    onSuccess: (updated) => {
      patchQueryData<Automation[]>(queryClient, keys.automations(projectId), (old) =>
        old?.map((rule) => (rule.id === updated.id ? updated : rule)),
      );
      queryClient.setQueryData<Automation>(keys.automation(projectId, updated.id), updated);
      void queryClient.invalidateQueries({ queryKey: keys.automations(projectId) });
    },
    meta: { silent: true },
  });
}

export function useDeleteAutomation(projectId: string) {
  const queryClient = useQueryClient();
  return useMutation({
    mutationFn: (id: string) => api.delete<void>(`/projects/${projectId}/automations/${id}`),
    onSuccess: (_data, id) => {
      patchQueryData<Automation[]>(queryClient, keys.automations(projectId), (old) =>
        old ? old.filter((rule) => rule.id !== id) : old,
      );
      queryClient.removeQueries({ queryKey: keys.automation(projectId, id) });
    },
  });
}

export function useAutomationRuns(
  projectId: string,
  automationId: string,
  enabled = true,
  state?: AutomationRunState,
) {
  return useInfiniteQuery({
    queryKey: keys.automationRuns(projectId, automationId, state),
    queryFn: ({ pageParam, signal }) =>
      api.get<AutomationRun[]>(
        `/projects/${projectId}/automations/${automationId}/runs`,
        {
          ...(pageParam ? { before: pageParam } : {}),
          ...(state ? { state } : {}),
          limit: runsPage,
        },
        signal,
      ),
    initialPageParam: "",
    getNextPageParam: (last) => (last.length < runsPage ? undefined : last.at(-1)?.id),
    enabled,
  });
}

export function useTryAutomation(projectId: string) {
  return useMutation({
    mutationFn: (input: AutomationTryInput) =>
      api.post<AutomationTrial>(`/projects/${projectId}/automations/try`, input),
    meta: { silent: true },
  });
}
