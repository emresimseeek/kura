import {
  type InfiniteData,
  infiniteQueryOptions,
  keepPreviousData,
  type QueryClient,
  queryOptions,
  useInfiniteQuery,
  useMutation,
  useQuery,
  useQueryClient,
} from "@tanstack/react-query";
import { api } from "./client";
import { keys } from "./keys";
import { newChange } from "./last-change";
import { useOptimisticMutation } from "./optimistic";
import { patchQueryData } from "./query-client";
import type {
  Burndown,
  ChangedRelease,
  ImportResult,
  NotificationKind,
  NotificationList,
  NotificationQuery,
  Release,
  ReleaseState,
  ReleaseTag,
  SearchKind,
  SearchResult,
  Sprint,
  Trash,
  VelocityEntry,
} from "./types";

// Sprints and releases

export function sprintsQuery(projectId: string | undefined) {
  return queryOptions({
    queryKey: keys.sprints(projectId ?? ""),
    queryFn: ({ signal }) => api.get<Sprint[]>(`/projects/${projectId}/sprints`, undefined, signal),
    enabled: projectId !== undefined,
  });
}

export function useSprints(projectId: string | undefined) {
  return useQuery(sprintsQuery(projectId));
}

export function releasesQuery(projectId: string | undefined) {
  return queryOptions({
    queryKey: keys.releases(projectId ?? ""),
    queryFn: ({ signal }) =>
      api.get<Release[]>(`/projects/${projectId}/releases`, undefined, signal),
    enabled: projectId !== undefined,
  });
}

export function useReleases(projectId: string | undefined) {
  return useQuery(releasesQuery(projectId));
}

/** Sprints and releases change issues too, so those load again as well. */
function refreshPlanning(queryClient: QueryClient, workspaceId: string, projectId: string) {
  return Promise.all([
    queryClient.invalidateQueries({ queryKey: keys.project(projectId) }),
    queryClient.invalidateQueries({ queryKey: keys.issues(workspaceId) }),
    queryClient.invalidateQueries({ queryKey: ["issue"] }),
    queryClient.invalidateQueries({ queryKey: ["sprint"] }),
  ]);
}

function usePlanningChange<Input, Output>(
  workspaceId: string,
  projectId: string,
  mutationFn: (input: Input) => Promise<Output>,
) {
  const queryClient = useQueryClient();
  return useMutation({
    mutationFn,
    onSuccess: () => refreshPlanning(queryClient, workspaceId, projectId),
  });
}

export interface SprintInput {
  name: string;
  goal: string;
  start_date: string;
  end_date: string;
}

export function useSaveSprint(workspaceId: string, projectId: string) {
  return usePlanningChange(
    workspaceId,
    projectId,
    ({ id, input }: { id?: string; input: SprintInput }) =>
      id ? api.patch(`/sprints/${id}`, input) : api.post(`/projects/${projectId}/sprints`, input),
  );
}

export function useDeleteSprint(workspaceId: string, projectId: string) {
  return usePlanningChange(workspaceId, projectId, (id: string) => api.delete(`/sprints/${id}`));
}

export function useStartSprint(workspaceId: string, projectId: string) {
  return usePlanningChange(
    workspaceId,
    projectId,
    ({ id, ...dates }: { id: string; start_date: string; end_date: string }) =>
      api.post(`/sprints/${id}/start`, dates),
  );
}

export function useCloseSprint(workspaceId: string, projectId: string) {
  return usePlanningChange(
    workspaceId,
    projectId,
    ({ id, moveOpenTo }: { id: string; moveOpenTo: string }) =>
      api.post(`/sprints/${id}/close`, { move_open_to: moveOpenTo }),
  );
}

/** What is left out stays as it is. A new release needs a name. */
export interface ReleaseInput {
  name?: string;
  notes?: string;
  /** "" removes the date. */
  release_date?: string;
  state?: ReleaseState;
  /** Takes the notes from GitHub in place of those that are here. */
  notes_from?: "github";
}

export function useSaveRelease(workspaceId: string, projectId: string) {
  return usePlanningChange(
    workspaceId,
    projectId,
    ({ id, input }: { id?: string; input: ReleaseInput }) =>
      id
        ? api.patch<Release>(`/releases/${id}`, input)
        : api.post<Release>(`/projects/${projectId}/releases`, input),
  );
}

/** The most that one request takes. */
const issuesAtOnce = 500;

export interface ReleaseIssuesInput {
  id: string;
  /** Keys or IDs, at most 500 at once. The same for remove. */
  add?: string[];
  remove?: string[];
  /** Also adds the finished issues that are in no release, those of release_id none and category done. */
  add_done?: boolean;
}

export function useChangeReleaseIssues(workspaceId: string, projectId: string) {
  return usePlanningChange(workspaceId, projectId, ({ id, ...input }: ReleaseIssuesInput) =>
    api.post<ChangedRelease>(`/releases/${id}/issues`, input),
  );
}

/** Plans a release that starts with issues in it. Those to remove are left out of add_done. */
export function usePlanRelease(workspaceId: string, projectId: string) {
  return usePlanningChange(
    workspaceId,
    projectId,
    (input: ReleaseInput & Omit<ReleaseIssuesInput, "id">) =>
      api.post<ChangedRelease>(`/projects/${projectId}/releases`, input),
  );
}

/** Moves open issues of a release that came out without them to another one. */
export function useMoveReleaseIssues(workspaceId: string, projectId: string) {
  return usePlanningChange(
    workspaceId,
    projectId,
    async ({ from, to, ids }: { from: string; to: string; ids: string[] }) => {
      // First the new place, so that a failure in between leaves them in both and loses none.
      const change = newChange();
      for (let start = 0; start < ids.length; start += issuesAtOnce) {
        const part = ids.slice(start, start + issuesAtOnce);
        await api.post(`/releases/${to}/issues`, { add: part }, change);
        await api.post(`/releases/${from}/issues`, { remove: part }, change);
      }
    },
  );
}

/**
 * Releases a planned release. Its open issues move to another planned one, or out of it with "none".
 * They stay when moveOpenTo is left out. A date replaces the planned one.
 */
export function useShipRelease(workspaceId: string, projectId: string) {
  return usePlanningChange(
    workspaceId,
    projectId,
    async ({ id, date, moveOpenTo }: { id: string; date?: string; moveOpenTo?: string }) => {
      if (date) await api.patch(`/releases/${id}`, { release_date: date });
      return api.post<Release>(`/releases/${id}/release`, { move_open_to: moveOpenTo });
    },
  );
}

/** Drafts notes from the finished issues of a release. Nothing is saved. */
export function useDraftReleaseNotes() {
  return useMutation({
    mutationFn: async (id: string) =>
      (await api.get<{ notes: string }>(`/releases/${id}/notes`)).notes,
  });
}

/** Puts a sprint or release after another one, or first with "". */
export function useReorder(workspaceId: string, projectId: string, kind: "sprints" | "releases") {
  const queryClient = useQueryClient();
  return useMutation({
    mutationFn: ({ id, afterId }: { id: string; afterId: string }) =>
      api.patch(`/${kind}/${id}`, { after_id: afterId }),
    onSuccess: () => refreshPlanning(queryClient, workspaceId, projectId),
  });
}

export function useDeleteRelease(workspaceId: string, projectId: string) {
  return usePlanningChange(workspaceId, projectId, (id: string) => api.delete(`/releases/${id}`));
}

export function useStopReleaseTag(workspaceId: string, projectId: string) {
  const queryClient = useQueryClient();
  return useMutation({
    mutationFn: ({ id, note }: { id: string; note?: string }) =>
      api.post<ReleaseTag>(`/releases/${id}/tag/stop`, { note: note?.trim() || undefined }),
    onSuccess: () =>
      Promise.all([
        queryClient.invalidateQueries({ queryKey: keys.releases(projectId) }),
        queryClient.invalidateQueries({ queryKey: keys.needsYou(workspaceId) }),
        queryClient.invalidateQueries({ queryKey: [...keys.workspace(workspaceId), "activity"] }),
      ]),
  });
}

export function useTagReleaseNow(workspaceId: string, projectId: string) {
  const queryClient = useQueryClient();
  return useMutation({
    mutationFn: (id: string) => api.post<ReleaseTag>(`/releases/${id}/tag/now`),
    onSuccess: () =>
      Promise.all([
        queryClient.invalidateQueries({ queryKey: keys.releases(projectId) }),
        queryClient.invalidateQueries({ queryKey: keys.needsYou(workspaceId) }),
        queryClient.invalidateQueries({ queryKey: [...keys.workspace(workspaceId), "activity"] }),
      ]),
  });
}

// Reports

export function useBurndown(sprintId: string | undefined) {
  return useQuery({
    queryKey: keys.burndown(sprintId ?? ""),
    queryFn: ({ signal }) => api.get<Burndown>(`/sprints/${sprintId}/burndown`, undefined, signal),
    enabled: sprintId !== undefined,
  });
}

export function velocityQuery(projectId: string) {
  return queryOptions({
    queryKey: keys.velocity(projectId),
    queryFn: ({ signal }) =>
      api.get<VelocityEntry[]>(`/projects/${projectId}/velocity`, undefined, signal),
  });
}

export function useVelocity(projectId: string) {
  return useQuery(velocityQuery(projectId));
}

// Inbox

const inboxPage = 50;

interface InboxQuery {
  unread: boolean;
  /** Only where the person was mentioned. */
  mentions?: boolean;
  workspaceId?: string;
}

/** Leave workspaceId out for every workspace. */
export function inboxQuery({ unread, mentions, workspaceId }: InboxQuery) {
  const kind: NotificationKind[] | undefined = mentions ? ["mentioned"] : undefined;
  return infiniteQueryOptions({
    queryKey: keys.notificationList({ unread, workspace_id: workspaceId, kind }),
    queryFn: ({ pageParam, signal }) =>
      api.get<NotificationList>(
        "/me/notifications",
        {
          unread: unread || undefined,
          workspace_id: workspaceId,
          kind,
          before: pageParam,
          limit: inboxPage,
        },
        signal,
      ),
    initialPageParam: "",
    getNextPageParam: (last) => (last.items.length < inboxPage ? undefined : last.items.at(-1)?.id),
  });
}

export function useInbox(query: InboxQuery) {
  return useInfiniteQuery(inboxQuery(query));
}

const isInfiniteNotifications = (data: unknown): data is InfiniteData<NotificationList> =>
  typeof data === "object" && data !== null && "pages" in data;

function adjustNotificationCounts(
  list: NotificationList,
  totalDelta: number,
  byWorkspaceDelta: ReadonlyMap<string, number>,
  systemDelta: number,
): NotificationList {
  let byWorkspace = list.unread_by_workspace;
  if (byWorkspace && byWorkspaceDelta.size > 0) {
    byWorkspace = { ...byWorkspace };
    for (const [workspaceId, delta] of byWorkspaceDelta) {
      byWorkspace[workspaceId] = Math.max(0, (byWorkspace[workspaceId] ?? 0) + delta);
    }
  }
  return {
    ...list,
    unread: Math.max(0, list.unread + totalDelta),
    ...(byWorkspace && { unread_by_workspace: byWorkspace }),
    ...(list.unread_system !== undefined && {
      unread_system: Math.max(0, list.unread_system + systemDelta),
    }),
  };
}

function clearNotificationCounts(list: NotificationList): NotificationList {
  return {
    ...list,
    unread: 0,
    ...(list.unread_by_workspace && { unread_by_workspace: {} }),
    ...(list.unread_system !== undefined && { unread_system: 0 }),
  };
}

type MarkReadBody = { ids?: string[]; all?: boolean; read?: boolean };

function applyMarkRead(queryClient: QueryClient, body: MarkReadBody) {
  const markAsRead = body.read !== false;
  const now = Date.now();
  const listEntries = queryClient.getQueriesData<InfiniteData<NotificationList> | NotificationList>(
    { queryKey: ["notifications", "list"] },
  );

  if (body.all) {
    if (!markAsRead) return;
    patchQueryData<NotificationList>(
      queryClient,
      keys.unreadCount,
      (old) => old && clearNotificationCounts(old),
    );
    for (const [queryKey, data] of listEntries) {
      if (!data) continue;
      const query = queryKey[2] as NotificationQuery | undefined;
      if (isInfiniteNotifications(data)) {
        patchQueryData<InfiniteData<NotificationList>>(queryClient, queryKey, {
          ...data,
          pages: data.pages.map((page) => ({
            ...clearNotificationCounts(page),
            items: query?.unread
              ? []
              : page.items.map((item) =>
                  item.read_at === null ? { ...item, read_at: now } : item,
                ),
          })),
        });
      } else {
        patchQueryData<NotificationList>(queryClient, queryKey, {
          ...clearNotificationCounts(data),
          items: query?.unread
            ? []
            : data.items.map((item) => (item.read_at === null ? { ...item, read_at: now } : item)),
        });
      }
    }
    return;
  }

  if (!body.ids || body.ids.length === 0) return;
  const idSet = new Set(body.ids);
  const seen = new Set<string>();
  const byWorkspaceDelta = new Map<string, number>();
  let totalDelta = 0;
  let systemDelta = 0;

  // Count each changed notification once even when it is cached in several lists.
  for (const [, data] of listEntries) {
    if (!data) continue;
    const pages = isInfiniteNotifications(data) ? data.pages : [data];
    for (const page of pages) {
      for (const item of page.items) {
        if (!idSet.has(item.id) || seen.has(item.id)) continue;
        seen.add(item.id);
        const isUnread = item.read_at === null;
        const delta = markAsRead && isUnread ? -1 : !markAsRead && !isUnread ? 1 : 0;
        if (delta === 0) continue;
        totalDelta += delta;
        const wsId = item.event.workspace_id;
        if (!wsId) systemDelta += delta;
        else byWorkspaceDelta.set(wsId, (byWorkspaceDelta.get(wsId) ?? 0) + delta);
      }
    }
  }

  const updatePage = (page: NotificationList, unreadOnly: boolean): NotificationList => {
    const counted = adjustNotificationCounts(page, totalDelta, byWorkspaceDelta, systemDelta);
    if (markAsRead && unreadOnly) {
      return { ...counted, items: page.items.filter((item) => !idSet.has(item.id)) };
    }
    return {
      ...counted,
      items: page.items.map((item) =>
        idSet.has(item.id) ? { ...item, read_at: markAsRead ? (item.read_at ?? now) : null } : item,
      ),
    };
  };

  patchQueryData<NotificationList>(
    queryClient,
    keys.unreadCount,
    (old) => old && adjustNotificationCounts(old, totalDelta, byWorkspaceDelta, systemDelta),
  );
  for (const [queryKey, data] of listEntries) {
    if (!data) continue;
    const unreadOnly = Boolean((queryKey[2] as NotificationQuery | undefined)?.unread);
    if (isInfiniteNotifications(data)) {
      patchQueryData<InfiniteData<NotificationList>>(queryClient, queryKey, {
        ...data,
        pages: data.pages.map((page) => updatePage(page, unreadOnly)),
      });
    } else {
      patchQueryData<NotificationList>(queryClient, queryKey, updatePage(data, unreadOnly));
    }
  }
}

export function useMarkRead(options: { background?: boolean } = {}) {
  return useOptimisticMutation<MarkReadBody>({
    scope: "notifications",
    filters: [{ queryKey: keys.notifications }],
    mutationFn: (body) => api.post("/me/notifications/read", body),
    patch: (body) => (queryClient) => applyMarkRead(queryClient, body),
    invalidate: [keys.notifications],
    meta: { silent: false, background: options.background },
  });
}

/** How many IDs fit into one address. */
const deletedAtOnce = 100;

export function useDeleteNotifications() {
  const queryClient = useQueryClient();
  return useMutation({
    scope: { id: "notifications" },
    mutationFn: async ({ ids, ...query }: { ids?: string[]; read?: boolean; all?: boolean }) => {
      if (!ids) return api.delete("/me/notifications", query);
      for (let start = 0; start < ids.length; start += deletedAtOnce) {
        await api.delete("/me/notifications", { ids: ids.slice(start, start + deletedAtOnce) });
      }
    },
    onSuccess: () => queryClient.invalidateQueries({ queryKey: keys.notifications }),
    meta: { silent: false, background: false },
  });
}

// Search

export interface SearchInput {
  q: string;
  project_id?: string;
  prefer_project_id?: string;
  kind?: SearchKind;
}

export interface SearchPage {
  items: SearchResult[];
  /** Number of matching results up to 1000, or "1000+", from X-Total-Count. */
  total: string | null;
}

export function searchQuery(workspaceId: string, input: SearchInput) {
  return queryOptions({
    queryKey: keys.search(workspaceId, input),
    queryFn: async ({ signal }): Promise<SearchPage> => {
      const { data, headers } = await api.getWithHeaders<SearchResult[]>(
        `/workspaces/${workspaceId}/search`,
        { ...input },
        signal,
      );
      return { items: data, total: headers.get("X-Total-Count") };
    },
  });
}

/** Asks from the given length on. While the text changes, the previous matches stay on screen. */
export function useSearchResults(workspaceId: string, input: SearchInput, minLength = 1) {
  return useQuery({
    ...searchQuery(workspaceId, input),
    enabled: input.q.length >= minLength,
    placeholderData: keepPreviousData,
    select: (page) => page.items,
  });
}

/** Full search response including the X-Total-Count header. */
export function useSearchPage(workspaceId: string, input: SearchInput, minLength = 1) {
  return useQuery({
    ...searchQuery(workspaceId, input),
    enabled: input.q.length >= minLength,
    placeholderData: keepPreviousData,
  });
}

// Trash

export function trashQuery(workspaceId: string) {
  return queryOptions({
    queryKey: keys.trash(workspaceId),
    queryFn: ({ signal }) => api.get<Trash>(`/workspaces/${workspaceId}/trash`, undefined, signal),
  });
}

export function useTrash(workspaceId: string) {
  return useQuery(trashQuery(workspaceId));
}

export interface TrashItem {
  kind: "issue" | "page";
  id: string;
}

function useTrashChange(
  workspaceId: string,
  mutationFn: (item: TrashItem) => Promise<unknown>,
  silent: boolean,
) {
  const queryClient = useQueryClient();
  return useMutation({
    mutationFn,
    onSuccess: () =>
      Promise.all(
        [
          keys.trash(workspaceId),
          keys.issues(workspaceId),
          keys.projects(workspaceId),
          ["issue"],
          ["pages"],
          ["page"],
        ].map((queryKey) => queryClient.invalidateQueries({ queryKey })),
      ),
    meta: { silent },
  });
}

export function useRestore(workspaceId: string) {
  return useTrashChange(workspaceId, ({ kind, id }) => api.post(`/${kind}s/${id}/restore`), false);
}

export function usePurge(workspaceId: string) {
  return useTrashChange(
    workspaceId,
    ({ kind, id }) => api.delete(`/${kind}s/${id}`, { permanent: true }),
    true,
  );
}

// Import

export function useImport(workspaceId: string) {
  const queryClient = useQueryClient();
  return useMutation({
    mutationFn: ({ file, fields }: { file: File; fields: Record<string, string> }) =>
      api.upload<ImportResult>(`/workspaces/${workspaceId}/import`, file, fields),
    onSuccess: () =>
      Promise.all([
        queryClient.invalidateQueries({ queryKey: keys.workspace(workspaceId) }),
        queryClient.invalidateQueries({ queryKey: keys.issues(workspaceId) }),
        queryClient.invalidateQueries({ queryKey: ["project"] }),
      ]),
    meta: { silent: true },
  });
}
