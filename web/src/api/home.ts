import { queryOptions, useQuery } from "@tanstack/react-query";
import { api } from "./client";
import { keys } from "./keys";
import type { Home, NotificationList } from "./types";

export function homeQuery(workspaceId: string) {
  return queryOptions({
    queryKey: keys.home(workspaceId),
    queryFn: ({ signal }) => api.get<Home>(`/workspaces/${workspaceId}/home`, undefined, signal),
  });
}

export function useHome(workspaceId: string) {
  return useQuery(homeQuery(workspaceId));
}

/** The newest unread notifications of one workspace, and notices without one. */
export function unreadHereQuery(workspaceId: string) {
  const query = { unread: true, workspace_id: workspaceId, include_system: true, limit: 5 };
  return queryOptions({
    queryKey: keys.notificationList(query),
    queryFn: ({ signal }) => api.get<NotificationList>("/me/notifications", query, signal),
  });
}

export function useUnreadHere(workspaceId: string) {
  return useQuery(unreadHereQuery(workspaceId));
}
