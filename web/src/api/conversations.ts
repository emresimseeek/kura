import {
  infiniteQueryOptions,
  queryOptions,
  useInfiniteQuery,
  useQuery,
} from "@tanstack/react-query";
import { api } from "./client";
import { keys } from "./keys";
import type {
  ConversationList,
  ConversationMessagesPage,
  ConversationTab,
  Question,
} from "./types";

export interface ConversationFilter {
  tab: ConversationTab;
  project_id?: string;
  with?: string;
  from?: string;
  to?: string;
}

export function conversationsQuery(workspaceId: string, filter: ConversationFilter) {
  return infiniteQueryOptions({
    queryKey: keys.conversationList(workspaceId, filter),
    initialPageParam: "" as string,
    queryFn: ({ pageParam, signal }) =>
      api.get<ConversationList>(
        `/workspaces/${workspaceId}/conversations`,
        {
          tab: filter.tab,
          ...(filter.project_id ? { project_id: filter.project_id } : {}),
          ...(filter.with ? { with: filter.with } : {}),
          ...(filter.from ? { from: filter.from } : {}),
          ...(filter.to ? { to: filter.to } : {}),
          ...(pageParam ? { before: pageParam } : {}),
          limit: 50,
        },
        signal,
      ),
    getNextPageParam: (last) => last.next ?? undefined,
  });
}

export function useConversations(workspaceId: string, filter: ConversationFilter) {
  return useInfiniteQuery(conversationsQuery(workspaceId, filter));
}

export function conversationCountQuery(workspaceId: string) {
  return queryOptions({
    queryKey: keys.conversationCount(workspaceId),
    queryFn: ({ signal }) =>
      api.get<ConversationList>(
        `/workspaces/${workspaceId}/conversations`,
        { tab: "you", limit: 1 },
        signal,
      ),
  });
}

export function useConversationsCount(workspaceId: string): number {
  const { data } = useQuery({
    ...conversationCountQuery(workspaceId),
    select: (res) => res.counts.you,
  });
  return data ?? 0;
}

export function useConversationMessages(id: string | undefined) {
  return useInfiniteQuery({
    queryKey: keys.conversationMessages(id ?? ""),
    enabled: Boolean(id?.startsWith("m:")),
    initialPageParam: "" as string,
    queryFn: ({ pageParam, signal }) =>
      api.get<ConversationMessagesPage>(
        `/conversations/${encodeURIComponent(id ?? "")}`,
        { ...(pageParam ? { before: pageParam } : {}), limit: 50 },
        signal,
      ),
    getNextPageParam: (last) => last.next ?? undefined,
  });
}

export function useQuestionDetail(id: string | undefined) {
  return useQuery({
    queryKey: ["question", id ?? ""],
    enabled: Boolean(id && !id.startsWith("m:")),
    queryFn: ({ signal }) =>
      api.get<Question>(`/questions/${encodeURIComponent(id ?? "")}`, undefined, signal),
  });
}
