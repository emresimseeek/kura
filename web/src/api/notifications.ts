import { queryOptions, useQuery } from "@tanstack/react-query";
import { api } from "./client";
import { keys } from "./keys";
import type { NotificationList } from "./types";

export interface UnreadCounts {
  total: number;
  byWorkspace: Record<string, number>;
  system: number;
}

const emptyUnread: UnreadCounts = { total: 0, byWorkspace: {}, system: 0 };

function selectCounts(list: NotificationList): UnreadCounts {
  return {
    total: list.unread,
    byWorkspace: list.unread_by_workspace ?? emptyUnread.byWorkspace,
    system: list.unread_system ?? 0,
  };
}

export const unreadQuery = queryOptions({
  queryKey: keys.unreadCount,
  queryFn: ({ signal }) =>
    api.get<NotificationList>("/me/notifications", { unread: true, limit: 1 }, signal),
});

/** Unread notifications across all workspaces, including notices without one. */
export function useUnreadCount(): number {
  const { data } = useQuery({ ...unreadQuery, select: (list) => list.unread });
  return data ?? 0;
}

/** Unread counts broken down by workspace and system notices in one request. */
export function useUnreadCounts(): UnreadCounts {
  const { data } = useQuery({ ...unreadQuery, select: selectCounts });
  return data ?? emptyUnread;
}

/** Unread notifications of the open workspace, plus notices that belong to no workspace. */
export function useUnreadHereCount(workspaceId: string): number {
  const counts = useUnreadCounts();
  return (counts.byWorkspace[workspaceId] ?? 0) + counts.system;
}
