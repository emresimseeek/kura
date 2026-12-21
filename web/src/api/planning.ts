import {
  type QueryClient,
  useInfiniteQuery,
  useMutation,
  useQuery,
  useQueryClient,
} from "@tanstack/react-query";
import { api } from "./client";
import { keys } from "./keys";
import type {
  Burndown,
  ImportResult,
  IssueList,
  IssueQuery,
  NotificationList,
  Release,
  ReleaseState,
  SearchKind,
  SearchResult,
  Space,
  Sprint,
  Trash,
  VelocityEntry,
} from "./types";

/** One screen shows every match, so this asks for as much as the server gives. */
export function useScheduleIssues(workspaceId: string, query: IssueQuery, enabled = true) {
  const full: IssueQuery = { ...query, limit: 5000 };
  return useQuery({
    queryKey: keys.issueList(workspaceId, full),
    queryFn: ({ signal }) => api.get<IssueList>(`/workspaces/${workspaceId}/issues`, full, signal),
    placeholderData: (previous) => previous,
    enabled,
  });
}

export interface DateChange {
  id: string;
  start_date?: string;
  due_date?: string;
}

/** Changes the dates of an issue. Lists show the new dates before the server answers. */
export function useReschedule(workspaceId: string) {
  const queryClient = useQueryClient();
  const lists = { queryKey: keys.issues(workspaceId) };
  return useMutation({
    mutationFn: ({ id, ...dates }: DateChange) => api.patch(`/issues/${id}`, dates),
    onMutate: async ({ id, ...dates }: DateChange) => {
      await queryClient.cancelQueries(lists);
      const before = queryClient.getQueriesData<IssueList>(lists);
      queryClient.setQueriesData<IssueList>(lists, (list) =>
        list?.items
          ? {
              ...list,
              items: list.items.map((item) => (item.id === id ? { ...item, ...dates } : item)),
            }
          : list,
      );
      return { before };
    },
    onError: (_error, _change, context) => {
      for (const [key, data] of context?.before ?? []) queryClient.setQueryData(key, data);
    },
    onSettled: () =>
      Promise.all([
        queryClient.invalidateQueries(lists),
        queryClient.invalidateQueries({ queryKey: ["issue"] }),
      ]),
  });
}

// Sprints and releases

export function useSprints(projectId: string | undefined) {
  return useQuery({
    queryKey: keys.sprints(projectId ?? ""),
    queryFn: ({ signal }) => api.get<Sprint[]>(`/projects/${projectId}/sprints`, undefined, signal),
    enabled: projectId !== undefined,
  });
}

export function useReleases(projectId: string | undefined) {
  return useQuery({
    queryKey: keys.releases(projectId ?? ""),
    queryFn: ({ signal }) =>
      api.get<Release[]>(`/projects/${projectId}/releases`, undefined, signal),
    enabled: projectId !== undefined,
  });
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

function usePlanningChange<Input>(
  workspaceId: string,
  projectId: string,
  mutationFn: (input: Input) => Promise<unknown>,
) {
  const queryClient = useQueryClient();
  return useMutation({
    mutationFn,
    onSuccess: () => refreshPlanning(queryClient, workspaceId, projectId),
    meta: { silent: true },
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

export interface ReleaseInput {
  name: string;
  notes: string;
  release_date: string;
  state?: ReleaseState;
}

export function useSaveRelease(workspaceId: string, projectId: string) {
  return usePlanningChange(
    workspaceId,
    projectId,
    ({ id, input }: { id?: string; input: ReleaseInput }) =>
      id ? api.patch(`/releases/${id}`, input) : api.post(`/projects/${projectId}/releases`, input),
  );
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

// Reports

export function useBurndown(sprintId: string | undefined) {
  return useQuery({
    queryKey: keys.burndown(sprintId ?? ""),
    queryFn: ({ signal }) => api.get<Burndown>(`/sprints/${sprintId}/burndown`, undefined, signal),
    enabled: sprintId !== undefined,
  });
}

export function useVelocity(projectId: string) {
  return useQuery({
    queryKey: keys.velocity(projectId),
    queryFn: ({ signal }) =>
      api.get<VelocityEntry[]>(`/projects/${projectId}/velocity`, undefined, signal),
  });
}

// Inbox

const inboxPage = 50;

/** Leave workspaceId out for every workspace. */
export function useInbox({ unread, workspaceId }: { unread: boolean; workspaceId?: string }) {
  return useInfiniteQuery({
    queryKey: keys.notificationList({ unread, workspace_id: workspaceId }),
    queryFn: ({ pageParam, signal }) =>
      api.get<NotificationList>(
        "/me/notifications",
        {
          unread: unread || undefined,
          workspace_id: workspaceId,
          before: pageParam,
          limit: inboxPage,
        },
        signal,
      ),
    initialPageParam: "",
    getNextPageParam: (last) => (last.items.length < inboxPage ? undefined : last.items.at(-1)?.id),
  });
}

function useInboxChange<Input>(mutationFn: (input: Input) => Promise<unknown>, silent = false) {
  const queryClient = useQueryClient();
  return useMutation({
    mutationFn,
    onSuccess: () => queryClient.invalidateQueries({ queryKey: keys.notifications }),
    meta: { silent },
  });
}

export function useMarkRead() {
  return useInboxChange((body: { ids?: string[]; all?: boolean; read?: boolean }) =>
    api.post("/me/notifications/read", body),
  );
}

/** How many IDs fit into one address. */
const deletedAtOnce = 100;

export function useDeleteNotifications() {
  return useInboxChange(
    async ({ ids, ...query }: { ids?: string[]; read?: boolean; all?: boolean }) => {
      if (!ids) return api.delete("/me/notifications", query);
      for (let start = 0; start < ids.length; start += deletedAtOnce) {
        await api.delete("/me/notifications", { ids: ids.slice(start, start + deletedAtOnce) });
      }
    },
  );
}

// Search

export function useSearchResults(
  workspaceId: string,
  query: { q: string; project_id?: string; kind?: SearchKind },
) {
  return useQuery({
    queryKey: keys.search(workspaceId, query),
    queryFn: ({ signal }) =>
      api.get<SearchResult[]>(`/workspaces/${workspaceId}/search`, query, signal),
    enabled: query.q !== "",
  });
}

// Trash

export function useTrash(workspaceId: string) {
  return useQuery({
    queryKey: keys.trash(workspaceId),
    queryFn: ({ signal }) => api.get<Trash>(`/workspaces/${workspaceId}/trash`, undefined, signal),
  });
}

export function useSpaces(workspaceId: string) {
  return useQuery({
    queryKey: keys.spaces(workspaceId),
    queryFn: ({ signal }) =>
      api.get<Space[]>(`/workspaces/${workspaceId}/spaces`, undefined, signal),
  });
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
