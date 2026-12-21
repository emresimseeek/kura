import { useQuery } from "@tanstack/react-query";
import { api } from "./client";
import { keys } from "./keys";
import type { PublicIssue, PublicIssueDetail, PublicIssueList, PublicProject } from "./types";

// These work without a session.

export function usePublicProject(id: string) {
  return useQuery({
    queryKey: keys.publicProject(id),
    queryFn: ({ signal }) => api.get<PublicProject>(`/public/projects/${id}`, undefined, signal),
  });
}

/** The most issues the server gives at once. */
const pageSize = 200;

/** Every issue of a public project, in the order of the board. */
export function usePublicIssues(projectId: string) {
  return useQuery({
    queryKey: keys.publicIssues(projectId),
    queryFn: async ({ signal }) => {
      const issues = new Map<string, PublicIssue>();
      for (let offset = 0; ; offset += pageSize) {
        const { items, total } = await api.get<PublicIssueList>(
          `/public/projects/${projectId}/issues`,
          { limit: pageSize, offset },
          signal,
        );
        // An issue that moves between two requests can come twice.
        for (const issue of items) issues.set(issue.id, issue);
        if (items.length < pageSize || offset + pageSize >= total) return [...issues.values()];
      }
    },
  });
}

/** Takes the ID or the key of an issue. */
export function usePublicIssue(projectId: string, ref: string) {
  return useQuery({
    queryKey: keys.publicIssue(projectId, ref),
    queryFn: ({ signal }) =>
      api.get<PublicIssueDetail>(
        `/public/projects/${projectId}/issues/${encodeURIComponent(ref)}`,
        undefined,
        signal,
      ),
    enabled: ref !== "",
  });
}
