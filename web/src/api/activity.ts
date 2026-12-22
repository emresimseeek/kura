import {
  infiniteQueryOptions,
  keepPreviousData,
  queryOptions,
  useInfiniteQuery,
  useQuery,
} from "@tanstack/react-query";
import { api } from "./client";
import { keys } from "./keys";
import type { ActivityEntry, HistoryEvent, Report, ReportQuery } from "./types";

const pageSize = 50;

/**
 * What happened to issues and pages, newest first. Leave projectId out for the whole workspace, and
 * personId for everybody.
 */
export function activityQuery(workspaceId: string, projectId?: string, personId?: string) {
  return infiniteQueryOptions({
    queryKey: keys.activity(workspaceId, projectId, personId),
    queryFn: ({ pageParam, signal }) =>
      api.get<ActivityEntry[]>(
        `/workspaces/${workspaceId}/activity`,
        { project_id: projectId, person_id: personId, before: pageParam, limit: pageSize },
        signal,
      ),
    initialPageParam: "",
    getNextPageParam: (last) => (last.length < pageSize ? undefined : last.at(-1)?.event.id),
  });
}

export function useActivity(workspaceId: string, projectId?: string, personId?: string) {
  return useInfiniteQuery(activityQuery(workspaceId, projectId, personId));
}

/** From when a report tells: since the last visit, midnight, a day or a week ago, or a time. */
export type ReportPeriod = "visit" | "today" | "day" | "week" | number;

const day = 24 * 60 * 60_000;

/** The first moment of a period. The server knows the last visit, so there is none for it. */
export function periodStart(period: ReportPeriod, now: number): number | undefined {
  switch (period) {
    case "visit":
      return undefined;
    case "today":
      return new Date(now).setHours(0, 0, 0, 0);
    case "day":
      return now - day;
    case "week":
      return now - 7 * day;
  }
  return period;
}

/** What happened in the projects of a workspace in a period. */
export function reportQuery(
  workspaceId: string,
  period: ReportPeriod,
  query: Omit<ReportQuery, "since"> = {},
) {
  return queryOptions({
    queryKey: keys.report(workspaceId, query, period),
    queryFn: ({ signal }) =>
      api.get<Report>(
        `/workspaces/${workspaceId}/report`,
        { ...query, since: periodStart(period, Date.now()) },
        signal,
      ),
  });
}

export function useReport(
  workspaceId: string,
  period: ReportPeriod,
  query?: Omit<ReportQuery, "since">,
) {
  return useQuery({
    ...reportQuery(workspaceId, period, query),
    // The old report stays while another period loads, but not that of another workspace.
    placeholderData: keepPreviousData,
  });
}

/** Notes that the person is here now, from which the server knows when they were away. */
export const noteVisit = (workspaceId: string) => api.post(`/workspaces/${workspaceId}/visit`);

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
