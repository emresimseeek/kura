import { useQuery } from "@tanstack/react-query";
import { api } from "./client";
import { keys } from "./keys";
import type { NotificationList } from "./types";

export function useUnreadCount(): number {
  const { data } = useQuery({
    queryKey: keys.unreadCount,
    queryFn: ({ signal }) =>
      api.get<NotificationList>("/me/notifications", { unread: true, limit: 1 }, signal),
    select: (list) => list.unread,
  });
  return data ?? 0;
}
