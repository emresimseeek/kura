import { queryOptions, useQuery } from "@tanstack/react-query";
import { api } from "./client";
import { keys } from "./keys";
import type { Flow } from "./types";

/** How much a project finishes, how long that takes and where it waits. */
export function flowQuery(projectId: string) {
  return queryOptions({
    queryKey: keys.flow(projectId),
    queryFn: ({ signal }) => api.get<Flow>(`/projects/${projectId}/flow`, undefined, signal),
  });
}

export function useFlow(projectId: string) {
  return useQuery(flowQuery(projectId));
}
