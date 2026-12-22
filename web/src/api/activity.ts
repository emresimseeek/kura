import { infiniteQueryOptions, useInfiniteQuery } from "@tanstack/react-query";
import { api } from "./client";
import { keys } from "./keys";
import type { ActivityEntry, HistoryEvent } from "./types";

const pageSize = 50;

/** What happened to issues and pages, newest first. Leave projectId out for the whole workspace. */
export function activityQuery(workspaceId: string, projectId?: string) {
  return infiniteQueryOptions({
    queryKey: keys.activity(workspaceId, projectId),
    queryFn: ({ pageParam, signal }) =>
      api.get<ActivityEntry[]>(
        `/workspaces/${workspaceId}/activity`,
        { project_id: projectId, before: pageParam, limit: pageSize },
        signal,
      ),
    initialPageParam: "",
    getNextPageParam: (last) => (last.length < pageSize ? undefined : last.at(-1)?.event.id),
  });
}

export function useActivity(workspaceId: string, projectId?: string) {
  return useInfiniteQuery(activityQuery(workspaceId, projectId));
}

/** What happened to one page, newest first. Its texts are kept as revisions. */
export function usePageHistory(pageId: string) {
  return useInfiniteQuery({
    queryKey: keys.pageHistory(pageId),
    queryFn: ({ pageParam, signal }) =>
      api.get<HistoryEvent[]>(
        `/pages/${pageId}/history`,
        { before: pageParam, limit: pageSize },
        signal,
      ),
    initialPageParam: "",
    getNextPageParam: (last) => (last.length < pageSize ? undefined : last.at(-1)?.id),
  });
}
