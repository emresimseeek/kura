import { queryOptions, useInfiniteQuery, useQuery } from "@tanstack/react-query";
import { api } from "./client";
import { keys } from "./keys";
import type {
  AdminOverview,
  AdminSettings,
  AdminUser,
  AdminUserInput,
  AdminWorkspace,
  AdminWorkspaceDetail,
  ApiKey,
  AuditEntry,
  AuthProvider,
  AuthProviderInput,
  AutoUpdateStatus,
  Delivery,
  NewAdminUser,
  NewWebhook,
  Provider,
  Session,
  System,
  Webhook,
  WebhookInput,
  WorkspaceRole,
} from "./types";
import { useAction } from "./use-action";

function useGet<T>(queryKey: readonly unknown[], path: string, query?: object) {
  return useQuery({ queryKey, queryFn: ({ signal }) => api.get<T>(path, query, signal) });
}

export const useOverview = () => useGet<AdminOverview>(keys.adminOverview, "/admin/overview");
export const useSystem = () => useGet<System>(keys.adminSystem, "/admin/system");
export const useTestEmail = () => useAction(() => api.post("/admin/test-email"));

export const adminSettingsQuery = queryOptions({
  queryKey: keys.adminSettings,
  queryFn: ({ signal }) => api.get<AdminSettings>("/admin/settings", undefined, signal),
});

export const useAdminSettings = () => useQuery(adminSettingsQuery);

export function useSaveAdminSettings() {
  return useAction(
    (input: Partial<Omit<AdminSettings, "reports_enabled" | "reports_reason">>) =>
      api.patch<AdminSettings>("/admin/settings", input),
    [keys.adminSettings, keys.adminAuthProviders, keys.instance, keys.adminSystem],
  );
}

export const adminAuthProvidersQuery = queryOptions({
  queryKey: keys.adminAuthProviders,
  queryFn: ({ signal }) => api.get<AuthProvider[]>("/admin/settings/providers", undefined, signal),
});

export const useAuthProviders = () => useQuery(adminAuthProvidersQuery);

export function useSaveAuthProvider() {
  return useAction(
    ({ provider, ...input }: AuthProviderInput & { provider: Provider }) =>
      api.put<AuthProvider>(`/admin/settings/providers/${provider}`, input),
    [keys.adminAuthProviders, keys.adminSettings, keys.instance, keys.adminSystem],
  );
}

export function useDeleteAuthProvider() {
  return useAction(
    (provider: Provider) => api.delete(`/admin/settings/providers/${provider}`),
    [keys.adminAuthProviders, keys.adminSettings, keys.instance, keys.adminSystem],
  );
}

export function useAllowAutoUpdate() {
  return useAction(
    (version: string) => api.post<AutoUpdateStatus>("/admin/autoupdate/allow", { version }),
    [keys.adminSystem],
  );
}

export function useInstallAutoUpdateNow() {
  return useAction(
    (version?: string) =>
      api.post<AutoUpdateStatus>("/admin/autoupdate/install-now", version ? { version } : {}),
    [keys.adminSystem],
  );
}

// Users

export const useAdminUsers = (q: string) =>
  useGet<AdminUser[]>(keys.adminUserList(q), "/admin/users", { q });

export function useCreateUser() {
  return useAction(
    (input: { name: string; email: string; is_admin: boolean }) =>
      api.post<NewAdminUser>("/admin/users", input),
    [keys.adminUsers],
  );
}

export function useUpdateUser() {
  return useAction(
    ({ id, ...input }: AdminUserInput & { id: string }) =>
      api.patch<AdminUser>(`/admin/users/${id}`, input),
    [keys.adminUsers],
  );
}

export function useDeleteUser() {
  return useAction((id: string) => api.delete(`/admin/users/${id}`), [keys.adminUsers]);
}

export function useResetLink() {
  return useAction((id: string) => api.post<{ url: string }>(`/admin/users/${id}/reset-password`));
}

export const useUserSessions = (id: string) =>
  useGet<Session[]>(keys.adminUserSessions(id), `/admin/users/${id}/sessions`);

export const useUserKeys = (id: string) =>
  useGet<ApiKey[]>(keys.adminUserKeys(id), `/admin/users/${id}/api-keys`);

/** Ends one session, or all of them with null. */
export function useEndUserSession(userId: string) {
  return useAction(
    (id: string | null) => api.delete(`/admin/users/${userId}/sessions${id ? `/${id}` : ""}`),
    [keys.adminUserSessions(userId)],
  );
}

export function useRevokeUserKey(userId: string) {
  return useAction(
    (id: string) => api.delete(`/admin/users/${userId}/api-keys/${id}`),
    [keys.adminUserKeys(userId)],
  );
}

// Workspaces

export const useAdminWorkspaces = () =>
  useGet<AdminWorkspace[]>(keys.adminWorkspaces, "/admin/workspaces");

export const useAdminWorkspace = (id: string) =>
  useGet<AdminWorkspaceDetail>(keys.adminWorkspace(id), `/admin/workspaces/${id}`);

export function useAdminDeleteWorkspace() {
  return useAction(
    (id: string) => api.delete(`/admin/workspaces/${id}`),
    [keys.adminWorkspaces, keys.workspaces],
  );
}

/** PUT also adds someone who is not a member yet. A null role removes. */
export function useAdminSetMember(workspaceId: string) {
  return useAction(
    ({ userId, role }: { userId: string; role: WorkspaceRole | null }) => {
      const path = `/admin/workspaces/${workspaceId}/members/${userId}`;
      return role ? api.put(path, { role }) : api.delete(path);
    },
    [keys.adminWorkspaces, keys.workspaces],
  );
}

// Audit log

const auditPage = 50;

export interface AuditFilter {
  /** One action such as "user.created", or "user" for all of its kind. */
  action?: string;
  actor_id?: string;
  target_type?: string;
  target_id?: string;
}

export function useAudit(filter: AuditFilter) {
  return useInfiniteQuery({
    queryKey: keys.adminAuditList(filter),
    queryFn: ({ pageParam, signal }) =>
      api.get<AuditEntry[]>(
        "/admin/audit",
        { ...filter, before: pageParam, limit: auditPage },
        signal,
      ),
    initialPageParam: "",
    getNextPageParam: (last) => (last.length < auditPage ? undefined : last.at(-1)?.id),
  });
}

// Webhooks

export const useWebhooks = () => useGet<Webhook[]>(keys.adminWebhooks, "/admin/webhooks");

/** A new webhook answers with its secret, shown only this once. */
export function useSaveWebhook() {
  return useAction(
    ({ id, ...input }: WebhookInput & { id?: string }) =>
      id
        ? api.patch<Webhook & Partial<NewWebhook>>(`/admin/webhooks/${id}`, input)
        : api.post<Webhook & Partial<NewWebhook>>("/admin/webhooks", input),
    [keys.adminWebhooks],
  );
}

export function useDeleteWebhook() {
  return useAction((id: string) => api.delete(`/admin/webhooks/${id}`), [keys.adminWebhooks]);
}

export function useRotateSecret() {
  return useAction((id: string) =>
    api.post<{ secret: string }>(`/admin/webhooks/${id}/rotate-secret`),
  );
}

export function useTestWebhook() {
  return useAction(
    (id: string) => api.post<Delivery>(`/admin/webhooks/${id}/test`),
    [keys.adminWebhooks],
  );
}

export const useDeliveries = (webhookId: string) =>
  useGet<Delivery[]>(keys.adminDeliveries(webhookId), `/admin/webhooks/${webhookId}/deliveries`);

export function useRetryDelivery(webhookId: string) {
  return useAction(
    (id: string) => api.post<Delivery>(`/admin/deliveries/${id}/retry`),
    [keys.adminDeliveries(webhookId)],
  );
}
