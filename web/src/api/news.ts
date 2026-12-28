import { useMutation, useQuery, useQueryClient } from "@tanstack/react-query";
import { api } from "./client";
import { keys } from "./keys";
import type { Account, ReleaseNews } from "./types";

export function useReleaseNews(locale: string, enabled = true) {
  return useQuery({
    queryKey: keys.news(locale),
    queryFn: ({ signal }) => api.get<ReleaseNews>("/news", { locale }, signal),
    enabled,
    staleTime: 5 * 60_000,
  });
}

export function useMarkNewsSeen() {
  const queryClient = useQueryClient();
  return useMutation({
    mutationFn: () => api.post<{ has_unseen_news: boolean }>("/me/news/seen"),
    meta: { background: true },
    onSuccess: (result) => {
      queryClient.setQueryData<Account>(keys.account, (prev) =>
        prev ? { ...prev, has_unseen_news: result.has_unseen_news } : prev,
      );
      void queryClient.invalidateQueries({ queryKey: ["news"] });
    },
  });
}
