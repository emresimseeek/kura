import { queryOptions, useQuery } from "@tanstack/react-query";
import { api } from "./client";
import { keys } from "./keys";
import type { NotificationList } from "./types";

export const unreadQuery = queryOptions({
  queryKey: keys.unreadCount,
  queryFn: ({ signal }) =>
    api.get<NotificationList>("/me/notifications", { unread: true, limit: 1 }, signal),
});

export function useUnreadCount(): number {
  const { data } = useQuery({ ...unreadQuery, select: (list) => list.unread });
  return data ?? 0;
}
