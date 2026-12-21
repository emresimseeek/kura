import { useQuery } from "@tanstack/react-query";
import { api } from "./client";
import { keys } from "./keys";
import type { Home, NotificationList } from "./types";

export function useHome(workspaceId: string) {
  return useQuery({
    queryKey: keys.home(workspaceId),
    queryFn: ({ signal }) => api.get<Home>(`/workspaces/${workspaceId}/home`, undefined, signal),
  });
}

/** The newest unread notifications of one workspace. */
export function useUnreadHere(workspaceId: string, limit: number) {
  const query = { unread: true, workspace_id: workspaceId, limit };
  return useQuery({
    queryKey: keys.notificationList(query),
    queryFn: ({ signal }) => api.get<NotificationList>("/me/notifications", query, signal),
  });
}
