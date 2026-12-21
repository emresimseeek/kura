import {
  type QueryClient,
  queryOptions,
  useMutation,
  useQueryClient,
  useSuspenseQuery,
} from "@tanstack/react-query";
import { setLocale } from "@/i18n";
import { clearDrafts } from "@/lib/drafts";
import { api } from "./client";
import { keys } from "./keys";
import type { Account } from "./types";

export const accountQuery = queryOptions({
  queryKey: keys.account,
  queryFn: async ({ signal }) => {
    const account = await api.get<Account>("/me", undefined, signal);
    setLocale(account.locale);
    return account;
  },
});

/** The signed-in person. Only for screens behind the sign-in guard, where it is already loaded. */
export function useAccount(): Account {
  return useSuspenseQuery(accountQuery).data;
}

/** Call after setup, sign-in or registration, before leaving for a page that needs an account. */
export function startSession(queryClient: QueryClient, account: Account) {
  queryClient.clear();
  queryClient.setQueryData(keys.account, account);
  setLocale(account.locale);
}

export interface AccountInput {
  name?: string;
  email?: string;
  locale?: string;
  time_zone?: string;
  avatar_file_id?: string;
  /** The current password, needed to change the email address. */
  password?: string;
}

export function useUpdateAccount() {
  const queryClient = useQueryClient();
  return useMutation({
    mutationFn: (input: AccountInput) => api.patch<Account>("/me", input),
    onSuccess: (account) => {
      queryClient.setQueryData(keys.account, account);
      setLocale(account.locale);
      return queryClient.invalidateQueries({ queryKey: ["workspace"] });
    },
  });
}

export function useSignOut() {
  return useMutation({
    mutationFn: () => api.post("/auth/logout"),
    onSuccess: () => {
      clearDrafts();
      // A full load drops everything the page holds in memory.
      window.location.assign("/sign-in");
    },
  });
}
