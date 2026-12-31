import { queryOptions, useQuery } from "@tanstack/react-query";
import { api } from "./client";
import { keys } from "./keys";
import type { PullUsageReport, Tokens, UsageReport } from "./types";

function usageQuery(of: "projects" | "workspaces", id: string) {
  return queryOptions({
    queryKey: keys.usage(of, id),
    queryFn: ({ signal }) => api.get<UsageReport>(`/${of}/${id}/usage`, undefined, signal),
  });
}

/** What the agents used in a project. */
export const projectUsageQuery = (projectId: string) => usageQuery("projects", projectId);

export function useProjectUsage(projectId: string) {
  return useQuery(projectUsageQuery(projectId));
}

/** Tokens per merged pull request for a project and period, split by model and kind of job. */
export function useProjectPullUsage(
  projectId: string,
  range: { since?: number; until?: number },
  enabled = true,
) {
  const { since, until } = range;
  return useQuery({
    queryKey: keys.pullUsage(projectId, since, until),
    queryFn: ({ signal }) =>
      api.get<PullUsageReport>(`/projects/${projectId}/usage/pulls`, { since, until }, signal),
    enabled,
  });
}

/** The same in all projects of a workspace that the person can read. */
export function useWorkspaceUsage(workspaceId: string) {
  return useQuery(usageQuery("workspaces", workspaceId));
}

/**
 * The one number for all four. What was read from the cache is often ten times as much as the rest
 * and would hide it.
 */
export const tokensOf = ({ input, cache_write, output }: Tokens) => input + cache_write + output;

export function sumOf(all: Tokens[]): Tokens {
  const sum = { input: 0, cache_write: 0, cache_read: 0, output: 0 };
  for (const one of all) {
    sum.input += one.input;
    sum.cache_write += one.cache_write;
    sum.cache_read += one.cache_read;
    sum.output += one.output;
  }
  return sum;
}
