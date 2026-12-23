import { queryOptions, useQuery } from "@tanstack/react-query";
import { api } from "./client";
import { keys } from "./keys";
import type { IssueTemplate, IssueTemplateInput } from "./types";
import { useAction } from "./use-action";

/** Those of a project in their order. */
export function issueTemplatesQuery(projectId: string | undefined) {
  return queryOptions({
    queryKey: keys.issueTemplates(projectId ?? ""),
    queryFn: ({ signal }) =>
      api.get<IssueTemplate[]>(`/projects/${projectId}/issue-templates`, undefined, signal),
    enabled: projectId !== undefined,
  });
}

export function useIssueTemplates(projectId: string | undefined) {
  return useQuery(issueTemplatesQuery(projectId));
}

/** Saves an issue with what stands below it. A template of the same name is replaced. */
export function useSaveIssueTemplate(projectId: string) {
  return useAction(
    ({ issueId, name }: { issueId: string; name: string }) =>
      api.post<IssueTemplate>(`/issues/${issueId}/template`, { name }),
    [keys.issueTemplates(projectId)],
  );
}

export function useUpdateIssueTemplate(projectId: string) {
  return useAction(
    ({ id, ...input }: IssueTemplateInput & { id: string }) =>
      api.patch<IssueTemplate>(`/issue-templates/${id}`, input),
    [keys.issueTemplates(projectId)],
  );
}

export function useDeleteIssueTemplate(projectId: string) {
  return useAction(
    (id: string) => api.delete(`/issue-templates/${id}`),
    [keys.issueTemplates(projectId)],
  );
}
