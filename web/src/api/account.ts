import {
  keepPreviousData,
  type QueryClient,
  queryOptions,
  useInfiniteQuery,
  useMutation,
  useQuery,
  useQueryClient,
  useSuspenseQuery,
} from "@tanstack/react-query";
import { setLocale } from "@/i18n";
import { clearDrafts, leaveFor } from "@/lib/drafts";
import { defaultLook, forgetOlderMode, getLook, type Look, olderMode, setLook } from "@/lib/theme";
import { api } from "./client";
import { keys } from "./keys";
import { useOptimisticMutation } from "./optimistic";
import { patchQueryData } from "./query-client";
import { sessionLeft, sessionStarted } from "./session";
import type {
  Account,
  ApiKey,
  ApiKeyCall,
  ApiKeyCallFilter,
  ApiKeyScope,
  CalendarFeed,
  NewApiKey,
  NotificationRule,
  NotificationSettings,
  OwnInvitation,
  ProjectView,
  Session,
  TwoFactorSetup,
  WeekStart,
  Workspace,
} from "./types";
import { useAction } from "./use-action";

const lookKey = ["look"];

function lookOf(account: Account): Look {
  return {
    mode: account.theme_mode ?? defaultLook.mode,
    ground: account.theme_ground,
    accent: account.theme_accent,
    font: account.theme_font,
    codeFont: account.theme_code_font,
  };
}

/** Language and theme follow the person to every device. */
function adopt(client: QueryClient, account: Account) {
  setLocale(account.locale);
  // A choice that is on its way to the server is newer than this answer.
  if (client.isMutating({ mutationKey: lookKey }) > 0) return;
  const mode = olderMode();
  if (mode === null || account.theme_mode !== null) {
    forgetOlderMode();
    setLook(lookOf(account));
    return;
  }
  // Chosen when the theme still belonged to the browser. The account takes it over, once.
  setLook({ ...lookOf(account), mode });
  api.patch<Account>("/me", { theme_mode: mode }).then(
    (next) => {
      forgetOlderMode();
      client.setQueryData(keys.account, next);
    },
    () => {
      // It stays in the browser until the next time.
    },
  );
}

export const accountQuery = queryOptions({
  queryKey: keys.account,
  queryFn: async ({ client, signal }) => {
    const account = await api.get<Account>("/me", undefined, signal);
    const before = client.getQueryData<Account>(keys.account);
    sessionStarted(account.id);
    if (before && before.id !== account.id) {
      // Somebody else signed in with this browser. Nothing of the page is theirs, and their account
      // must not get into this cache, or the data in it would be stored as theirs.
      leaveFor();
      return new Promise<never>(() => {});
    }
    adopt(client, account);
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
  sessionStarted(account.id);
  queryClient.setQueryData(keys.account, account);
  adopt(queryClient, account);
}

export interface AccountInput {
  name?: string;
  email?: string;
  locale?: string;
  time_zone?: string;
  week_start?: WeekStart;
  project_view?: ProjectView;
  show_github_star?: boolean;
  avatar_file_id?: string;
  /** The current password, needed to change the email address. */
  password?: string;
}

export function useUpdateAccount() {
  return useOptimisticMutation<AccountInput, Account>({
    scope: "account",
    filters: [{ queryKey: keys.account, exact: true }],
    mutationFn: (input) => api.patch<Account>("/me", input),
    fields: ({ show_github_star }, draft) => {
      if (show_github_star === undefined) return;
      draft.set<Account>(keys.account, { show_github_star });
    },
    applyAnswer: (queryClient, account, input) => {
      const starOnly =
        input.show_github_star !== undefined &&
        Object.entries(input).every(
          ([key, value]) => key === "show_github_star" || value === undefined,
        );
      if (starOnly) {
        patchQueryData<Account>(
          queryClient,
          keys.account,
          (old) => old && { ...old, show_github_star: account.show_github_star },
        );
      } else {
        queryClient.setQueryData(keys.account, account);
        setLocale(account.locale);
      }
    },
    invalidate: [["workspace"]],
  });
}

/** Changes the theme at once, here and in the account. */
export function useChangeLook() {
  const queryClient = useQueryClient();
  const { mutate } = useMutation({
    mutationKey: lookKey,
    // One after the other, so that the last choice is the one that stays.
    scope: { id: "look" },
    mutationFn: (change: Partial<Look>) =>
      api.patch<Account>("/me", {
        theme_mode: change.mode,
        theme_ground: change.ground,
        theme_accent: change.accent,
        theme_font: change.font,
        theme_code_font: change.codeFont,
      }),
    // An answer from before the change would bring the old theme back.
    onMutate: () => queryClient.cancelQueries({ queryKey: keys.account, exact: true }),
    onSuccess: (account) => queryClient.setQueryData(keys.account, account),
    onError: () => {
      const account = queryClient.getQueryData<Account>(keys.account);
      if (account && queryClient.isMutating({ mutationKey: lookKey }) === 1) {
        setLook(lookOf(account));
      }
    },
  });
  return (change: Partial<Look>) => {
    setLook({ ...getLook(), ...change });
    mutate(change);
  };
}

/** Nothing of the person stays in the browser. The other tabs do the same. */
async function leave() {
  clearDrafts();
  await sessionLeft();
  // A full load drops everything the page holds in memory.
  leaveFor("/sign-in");
}

export function useSignOut() {
  return useMutation({
    mutationFn: () => api.post("/auth/logout"),
    onSuccess: leave,
  });
}

/** Puts the account the server answered with into the cache. */
function useAccountChange<Input>(mutationFn: (input: Input) => Promise<Account>) {
  const queryClient = useQueryClient();
  return useMutation({
    mutationFn,
    onSuccess: (account) => queryClient.setQueryData(keys.account, account),
    meta: { silent: true },
  });
}

export function useUploadAvatar() {
  return useAccountChange((file: File) => api.upload<Account>("/me/avatar", file));
}

export function useRemoveAvatar() {
  return useAccountChange(() => api.patch<Account>("/me", { avatar_file_id: "" }));
}

export function useResendVerification() {
  return useAction(() => api.post("/me/verify-email"));
}

export function useDeleteAccount() {
  return useMutation({
    mutationFn: (password: string) => api.post("/me/delete", { password }),
    onSuccess: leave,
    meta: { silent: true },
  });
}

/** Open invitations to the verified address of the account. */
export function useOwnInvitations() {
  return useQuery({
    queryKey: keys.ownInvitations,
    queryFn: ({ signal }) => api.get<OwnInvitation[]>("/me/invitations", undefined, signal),
  });
}

export function useAnswerInvitation() {
  return useAction(
    ({ id, accept }: { id: string; accept: boolean }) =>
      api.post<Workspace | undefined>(`/me/invitations/${id}/${accept ? "accept" : "decline"}`),
    [keys.ownInvitations, keys.workspaces],
  );
}

export function useChangePassword() {
  return useAction(
    (input: { current?: string; next: string }) => api.post("/me/password", input),
    [keys.account],
  );
}

export function useSessions() {
  return useQuery({
    queryKey: keys.sessions,
    queryFn: ({ signal }) => api.get<Session[]>("/me/sessions", undefined, signal),
  });
}

/** Without an ID, every session but this one ends. */
export function useEndSession() {
  return useAction(
    (id: string | null) => api.delete(id ? `/me/sessions/${id}` : "/me/sessions"),
    [keys.sessions],
  );
}

export function useStartTwoFactor() {
  return useAction((password: string) => api.post<TwoFactorSetup>("/me/two-factor", { password }));
}

/** The account is loaded again by the caller, after the recovery codes were seen. */
export function useConfirmTwoFactor() {
  return useAction((code: string) =>
    api.post<{ recovery_codes: string[] }>("/me/two-factor/confirm", { code }),
  );
}

export function useDisableTwoFactor() {
  return useAction(
    (password: string) => api.post("/me/two-factor/disable", { password }),
    [keys.account],
  );
}

export function useUnlinkProvider() {
  return useAction((provider: string) => api.delete(`/me/providers/${provider}`), [keys.account]);
}

/**
 * The keys of the signed-in person and of all their agents, newest first, with those revoked in the
 * last 30 days. Give every to look again after so many milliseconds while the page is seen.
 */
export function useApiKeys(every?: number) {
  return useQuery({
    queryKey: keys.apiKeys,
    queryFn: ({ signal }) =>
      api.get<ApiKey[]>("/me/api-keys", { agents: true, revoked: true }, signal),
    refetchInterval: every,
  });
}

export interface ApiKeyInput {
  user_id?: string;
  name: string;
  scopes: ApiKeyScope[];
  project_ids: string[];
  expires_at?: number;
  /** Each program works under its own name. On when it is left out. */
  own_names?: boolean;
}

function useInvalidateKeyLists() {
  const queryClient = useQueryClient();
  return () =>
    Promise.all([
      queryClient.invalidateQueries({ queryKey: keys.apiKeys }),
      queryClient.invalidateQueries({
        predicate: (query) =>
          query.queryKey[0] === "workspace" && query.queryKey[2] === "connections",
      }),
    ]);
}

/** The answer holds the token. The server shows it only this once. */
export function useCreateApiKey() {
  const invalidate = useInvalidateKeyLists();
  return useMutation({
    mutationFn: (input: ApiKeyInput) => api.post<NewApiKey>("/me/api-keys", input),
    onSuccess: () => invalidate(),
  });
}

export interface ApiKeyChange {
  name?: string;
  /** False lets the key work in every project. An empty list of projects is refused instead. */
  limited?: boolean;
  /** Limits the key to these projects. */
  project_ids?: string[];
  /** 0 means never. */
  expires_at?: number;
  own_names?: boolean;
}

/** Changes a key without a new token. Its scopes stay. */
export function useUpdateApiKey() {
  const invalidate = useInvalidateKeyLists();
  return useMutation({
    mutationFn: ({ id, ...change }: ApiKeyChange & { id: string }) =>
      api.patch<ApiKey>(`/me/api-keys/${id}`, change),
    onSuccess: () => invalidate(),
  });
}

const callPage = 100;
/** A call is listed about two seconds after it. */
const callsAgain = 10_000;

/** What a key did, newest first, one page at a time. The first page follows what happens. */
export function useApiKeyCalls(id: string, only?: ApiKeyCallFilter) {
  return useInfiniteQuery({
    queryKey: keys.apiKeyCalls(id, only),
    queryFn: ({ signal, pageParam }) =>
      api.get<ApiKeyCall[]>(
        `/me/api-keys/${id}/calls`,
        { only, limit: callPage, before: pageParam },
        signal,
      ),
    initialPageParam: "",
    getNextPageParam: (page) => (page.length < callPage ? undefined : page.at(-1)?.id),
    refetchInterval: ({ state }) => (state.data?.pages.length === 1 ? callsAgain : false),
    // Another filter must not empty the table while it loads.
    placeholderData: keepPreviousData,
  });
}

export function useRevokeApiKey() {
  const invalidate = useInvalidateKeyLists();
  return useMutation({
    mutationFn: (id: string) => api.delete(`/me/api-keys/${id}`),
    onSuccess: () => invalidate(),
  });
}

export function useNotificationSettings() {
  return useQuery({
    queryKey: keys.notificationSettings,
    queryFn: ({ signal }) =>
      api.get<NotificationSettings>("/me/notification-settings", undefined, signal),
  });
}

export function useSaveNotificationSettings() {
  return useOptimisticMutation<
    Partial<Omit<NotificationSettings, "workspaces">>,
    NotificationSettings
  >({
    scope: "notification-settings",
    filters: [{ queryKey: keys.notificationSettings, exact: true }],
    mutationFn: (input) => api.patch<NotificationSettings>("/me/notification-settings", input),
    fields: ({ email }, draft) => {
      if (email === undefined) return;
      draft.set<NotificationSettings>(keys.notificationSettings, { email });
    },
    applyAnswer: (queryClient, saved) => {
      queryClient.setQueryData(keys.notificationSettings, saved);
    },
    invalidate: [keys.notificationSettings],
  });
}

/** A rule replaces the personal settings for one workspace. Null removes it. */
export function useSaveNotificationRule(workspaceId: string) {
  const path = `/me/notification-settings/workspaces/${workspaceId}`;
  return useAction(
    (rule: Omit<NotificationRule, "workspace_id"> | null) =>
      rule ? api.put(path, rule) : api.delete(path),
    [keys.notificationSettings],
  );
}

export function useCalendarFeed() {
  return useQuery({
    queryKey: keys.calendarFeed,
    queryFn: ({ signal }) => api.get<CalendarFeed>("/me/calendar-feed", undefined, signal),
  });
}

/** Creates or replaces the feed. Only this answer holds the address. */
export function useCreateCalendarFeed() {
  return useAction(
    (projectId: string | undefined) =>
      api.post<CalendarFeed>("/me/calendar-feed", { project_id: projectId }),
    [keys.calendarFeed],
  );
}

export function useDeleteCalendarFeed() {
  return useAction(() => api.delete("/me/calendar-feed"), [keys.calendarFeed]);
}
