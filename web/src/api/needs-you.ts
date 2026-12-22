import { queryOptions, useQuery } from "@tanstack/react-query";
import { api } from "./client";
import { keys } from "./keys";
import type { NeedsYou } from "./types";

/** The screen and the number in the sidebar share it. */
export function needsYouQuery(workspaceId: string) {
  return queryOptions({
    queryKey: keys.needsYou(workspaceId),
    queryFn: ({ signal }) =>
      api.get<NeedsYou>(`/workspaces/${workspaceId}/needs-you`, undefined, signal),
  });
}

export function useNeedsYou(workspaceId: string) {
  return useQuery(needsYouQuery(workspaceId));
}

export function useNeedsYouCount(workspaceId: string): number {
  const { data } = useQuery({ ...needsYouQuery(workspaceId), select: (needs) => needs.total });
  return data ?? 0;
}
