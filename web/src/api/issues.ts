import {
  keepPreviousData,
  type QueryClient,
  queryOptions,
  useInfiniteQuery,
  useMutation,
  useQuery,
  useQueryClient,
} from "@tanstack/react-query";
import { api } from "./client";
import {
  askToComplete,
  completeBulk,
  completed,
  mergeIssueInput,
  type Refused,
} from "./completion";
import { keys } from "./keys";
import { limits } from "./limits";
import type {
  ArchiveDone,
  BulkIssues,
  BulkResult,
  HistoryEvent,
  Issue,
  IssueCreate,
  IssueDetail,
  IssueInput,
  IssueLink,
  IssueLinkKind,
  IssueList,
  IssueMove,
  IssueQuery,
  IssueTransfer,
  MoveAll,
  SavedFilter,
  StoredFile,
  TimeEntry,
  TimeEntryInput,
} from "./types";

// Changes on their way to the server

type DetailPart = Partial<Omit<IssueDetail, keyof Issue>>;

/** New values for one issue, split into what lists hold and what only the open issue holds. */
interface Patch {
  id: string;
  issue: Partial<Issue>;
  detail: DetailPart;
}

/**
 * Patches the server has not answered yet. They are laid over every answer that arrives in the
 * meantime, so a refetch never shows the old state for a moment.
 */
const pending = new Set<Patch>();

/** The order of the issues of one project. */
export function compareRank(a: Issue, b: Issue): number {
  if (a.rank !== b.rank) return a.rank < b.rank ? -1 : 1;
  return a.id < b.id ? -1 : 1;
}

/**
 * The issue to follow for a place directly above the first of these, given the whole project. A
 * list shows only a part of the one order, and null would put an issue above all the others too.
 */
export function aboveFirst(
  items: Issue[],
  project: Issue[],
  moving: Issue[],
): Issue | null | undefined {
  const rest = (issue: Issue) => !moving.some(({ id }) => id === issue.id);
  const first = items.find(rest);
  if (!first) return undefined;
  const before = project.filter((issue) => rest(issue) && compareRank(issue, first) < 0);
  return before.sort(compareRank).at(-1) ?? null;
}

let placed = 0;

/**
 * A rank for the time until the server answers. Real ranks have no control characters, so it
 * sorts directly after the given rank and before the next one, and the latest comes first.
 */
function rankAfter(rank: string): string {
  placed = (placed + 1) % 31;
  return rank + String.fromCharCode(31 - placed);
}

/** Custom fields are changed one by one, everything else is replaced. */
function merge<T extends Issue>(issue: T, patch: Partial<Issue>): T {
  return { ...issue, ...patch, fields: { ...issue.fields, ...patch.fields } };
}

function patchList(list: IssueList, query: IssueQuery, { id, issue }: Patch): IssueList {
  const current = list.items.find((item) => item.id === id);
  if (!current) return list;
  const next = merge(current, issue);
  const gone =
    Boolean(next.archived_at) !== Boolean(query.archived) ||
    Boolean(next.deleted_at) !== Boolean(query.deleted);
  if (gone) {
    return { items: list.items.filter((item) => item !== current), total: list.total - 1 };
  }
  if (next.rank === current.rank || (query.sort ?? "rank") !== "rank") {
    return { ...list, items: list.items.map((item) => (item === current ? next : item)) };
  }
  const items = list.items.filter((item) => item !== current);
  const same = (item: Issue) => item.project_id === next.project_id;
  const before = items.findIndex((item) => same(item) && compareRank(item, next) > 0);
  items.splice(before < 0 ? items.findLastIndex(same) + 1 : before, 0, next);
  return { ...list, items };
}

function patchDetail(detail: IssueDetail, patch: Patch): IssueDetail {
  const apply = <T extends Issue>(issue: T): T =>
    issue.id === patch.id ? merge(issue, patch.issue) : issue;
  const next = {
    ...apply(detail),
    children: detail.children.map(apply),
    parent: detail.parent && apply(detail.parent),
    links: detail.links.map((link) => ({ ...link, issue: apply(link.issue) })),
  };
  return detail.id === patch.id ? { ...next, ...patch.detail } : next;
}

const isList = (data: unknown): data is IssueList =>
  typeof data === "object" && data !== null && "items" in data;

function eachList(
  queryClient: QueryClient,
  visit: (key: readonly unknown[], list: IssueList) => void,
) {
  for (const [key, data] of queryClient.getQueriesData({ queryKey: ["issues"] })) {
    // Issues found by the keys in a text have a longer key.
    if (key.length === 3 && isList(data)) visit(key, data);
  }
}

function eachDetail(
  queryClient: QueryClient,
  visit: (key: readonly unknown[], detail: IssueDetail) => void,
) {
  for (const [key, data] of queryClient.getQueriesData<IssueDetail>({ queryKey: ["issue"] })) {
    // Longer keys hold comments, history and time.
    if (data && key.length === 2) visit(key, data);
  }
}

function applyPatch(queryClient: QueryClient, patch: Patch) {
  eachList(queryClient, (key, list) => {
    queryClient.setQueryData(key, patchList(list, key[2] as IssueQuery, patch));
  });
  eachDetail(queryClient, (key, detail) => {
    queryClient.setQueryData(key, patchDetail(detail, patch));
  });
}

/** The issue as the screens know it now. */
function cachedIssue(queryClient: QueryClient, id: string): Issue | IssueDetail | undefined {
  let found: Issue | IssueDetail | undefined;
  eachList(queryClient, (_key, list) => {
    found ??= list.items.find((item) => item.id === id);
  });
  eachDetail(queryClient, (_key, detail) => {
    if (detail.id === id) found = detail;
    else found ??= detail.children.find((child) => child.id === id);
  });
  return found;
}

/** The patch that puts back what the given one replaces. */
function inverse(queryClient: QueryClient, patch: Patch): Patch {
  const current = cachedIssue(queryClient, patch.id);
  const pick = (names: string[]) =>
    Object.fromEntries(
      Object.entries(current ?? {}).filter(([name]) => names.includes(name)),
    ) as Partial<IssueDetail>;
  const issue = pick(Object.keys(patch.issue));
  if (patch.issue.fields) {
    const before = issue.fields ?? {};
    issue.fields = Object.fromEntries(
      Object.keys(patch.issue.fields).map((id) => [id, before[id] ?? null]),
    );
  }
  return { id: patch.id, issue, detail: pick(Object.keys(patch.detail)) };
}

function defined<T extends object>(values: T): Partial<T> {
  return Object.fromEntries(
    Object.entries(values).filter(([, value]) => value !== undefined),
  ) as Partial<T>;
}

/** What a change will look like, without what only the server knows. */
function patchFrom(id: string, input: IssueInput, current?: Issue): Patch {
  const orNull = (value: string | undefined) => (value === "" ? null : value);
  const { add_label_ids: added = [], remove_label_ids: removed = [] } = input;
  const relabelled =
    current && added.length + removed.length > 0
      ? [...new Set([...current.label_ids, ...added])].filter((label) => !removed.includes(label))
      : undefined;
  return {
    id,
    issue: defined({
      title: input.title,
      type_id: input.type_id,
      status_id: input.status_id,
      priority: input.priority,
      label_ids: input.label_ids ?? relabelled,
      fields: input.fields,
      assignee_id: orNull(input.assignee_id),
      parent_id: orNull(input.parent_id),
      sprint_id: orNull(input.sprint_id),
      start_date: orNull(input.start_date),
      due_date: orNull(input.due_date),
      recurrence: orNull(input.recurrence),
      estimate: input.estimate === 0 ? null : input.estimate,
    }) as Partial<Issue>,
    detail: defined({
      description: input.description,
      release_ids: input.release_ids,
    }) as DetailPart,
  };
}

function patchFromAnswer(answer: Issue | IssueDetail): Patch {
  if (!("description" in answer)) return { id: answer.id, issue: answer, detail: {} };
  const {
    description,
    urls,
    release_ids,
    links,
    children,
    parent,
    pages,
    files,
    watching,
    seconds_spent,
    ...issue
  } = answer;
  const detail = {
    description,
    urls,
    release_ids,
    links,
    children,
    parent,
    pages,
    files,
    watching,
    seconds_spent,
  };
  return { id: answer.id, issue, detail };
}

interface Written {
  patches: Patch[];
  undo: Patch[];
}

/**
 * A change that shows at once and is taken back when it fails. Writes run one after the other,
 * because a move may refer to the place of the issue moved just before.
 */
function useIssueWrite<Input, Answer>(options: {
  mutationFn: (input: Input) => Promise<Answer>;
  patches: (input: Input, queryClient: QueryClient) => Patch[];
  answer?: (answer: Answer) => Patch[];
  /** Loads the lists again although the answer is known, because it does not tell everything. */
  reload?: (answer: Answer) => boolean;
  /** How to send it again when a standard refuses it. The change is taken back until then. */
  refused?: (input: Input) => Refused;
  silent?: boolean;
}) {
  const queryClient = useQueryClient();
  const settle = ({ patches }: Written, results: Patch[]) => {
    for (const patch of patches) pending.delete(patch);
    for (const result of results) {
      applyPatch(queryClient, result);
      for (const later of pending) if (later.id === result.id) applyPatch(queryClient, later);
    }
  };
  return useMutation<Answer, Error, Input, Written>({
    mutationFn: options.mutationFn,
    scope: { id: "issues" },
    meta: { silent: options.silent },
    onMutate: (input) => {
      const patches = options.patches(input, queryClient);
      const undo = patches.map((patch) => inverse(queryClient, patch));
      for (const patch of patches) {
        pending.add(patch);
        applyPatch(queryClient, patch);
      }
      return { patches, undo };
    },
    onError: (error, input, written) => {
      if (written) settle(written, written.undo);
      if (options.refused) askToComplete(error, options.refused(input));
      void queryClient.invalidateQueries({ queryKey: ["issues"] });
    },
    onSuccess: (answer, _input, written) => {
      const known = options.answer?.(answer);
      settle(written, known ?? []);
      // The answer is already in place, and the live message that follows loads the lists again.
      void queryClient.invalidateQueries({
        queryKey: ["issues"],
        refetchType: known && !options.reload?.(answer) ? "none" : "active",
      });
    },
    onSettled: () => void queryClient.invalidateQueries({ queryKey: ["issue"] }),
  });
}

// Reading

export function issueListQuery(workspaceId: string, query: IssueQuery) {
  return queryOptions({
    queryKey: keys.issueList(workspaceId, query),
    queryFn: async ({ signal }) => {
      const list = await api.get<IssueList>(
        `/workspaces/${workspaceId}/issues`,
        { limit: limits.issuePage, ...query },
        signal,
      );
      return [...pending].reduce((result, patch) => patchList(result, query, patch), list);
    },
  });
}

/** Issues of a workspace. While the filters change, the previous result stays on screen. */
export function useIssues(
  workspaceId: string,
  query: IssueQuery,
  options: { enabled?: boolean } = {},
) {
  return useQuery({
    ...issueListQuery(workspaceId, query),
    placeholderData: keepPreviousData,
    enabled: options.enabled,
  });
}

/** How many issues match, whatever the screen shows of them. Asks again each time it is needed. */
export function useIssueCount(workspaceId: string, query: IssueQuery, enabled: boolean) {
  return useQuery({
    ...issueListQuery(workspaceId, { ...query, limit: 1 }),
    select: (list) => list.total,
    staleTime: 0,
    enabled,
  });
}

const keyPattern = /^[a-z][a-z0-9]{1,9}-\d+$/i;

/** Takes an ID or a key. The same key can exist in another workspace. */
export function issueQuery(workspaceId: string, ref: string) {
  const isKey = keyPattern.test(ref);
  return queryOptions({
    queryKey: isKey ? keys.issueByKey(workspaceId, ref.toUpperCase()) : keys.issue(ref),
    queryFn: async ({ signal }) => {
      const detail = await api.get<IssueDetail>(
        `/issues/${encodeURIComponent(ref)}`,
        { workspace_id: isKey ? workspaceId : undefined },
        signal,
      );
      return [...pending].reduce(patchDetail, detail);
    },
  });
}

export function useIssue(workspaceId: string, ref: string | undefined) {
  return useQuery({ ...issueQuery(workspaceId, ref ?? ""), enabled: Boolean(ref) });
}

// Writing

function useRefreshIssues() {
  const queryClient = useQueryClient();
  return () => {
    for (const queryKey of [["issues"], ["issue"], ["page"], ["workspace"]]) {
      void queryClient.invalidateQueries({ queryKey });
    }
  };
}

/** The form shows the error itself, so there is no toast. */
export function useCreateIssue() {
  const queryClient = useQueryClient();
  const refresh = useRefreshIssues();
  return useMutation({
    mutationFn: ({ projectId, ...input }: IssueCreate & { projectId: string }) =>
      api.post<IssueDetail>(`/projects/${projectId}/issues`, input),
    onSuccess: (issue) => {
      refresh();
      queryClient.setQueryData(keys.issue(issue.id), issue);
    },
    meta: { silent: true },
  });
}

export type IssueUpdate = IssueInput & { id: string };

function sendUpdate(id: string, change: IssueInput, filled?: IssueInput) {
  return api.patch<IssueDetail>(`/issues/${id}`, mergeIssueInput(change, filled));
}

const refusedUpdate = (id: string, change: IssueInput): Refused => ({
  kind: "issue",
  id,
  change,
  send: (filled) => sendUpdate(id, change, filled),
});

/** For actions that take no values: saves what was filled in, then runs the action. */
async function afterFilling<Answer>(
  id: string,
  filled: IssueInput | undefined,
  action: () => Promise<Answer>,
): Promise<Answer> {
  if (filled && Object.keys(filled).length > 0) await sendUpdate(id, filled);
  return action();
}

/** Send the revision along with the title. For longer texts there is useSaveIssueTexts. */
export function useUpdateIssue() {
  return useIssueWrite({
    mutationFn: ({ id, ...input }: IssueUpdate) => api.patch<IssueDetail>(`/issues/${id}`, input),
    patches: ({ id, ...input }, queryClient) => [
      patchFrom(id, input, cachedIssue(queryClient, id)),
    ],
    answer: (issue) => [patchFromAnswer(issue)],
    // The next issue of a series was created.
    reload: (issue) => issue.resolved_at !== null,
    refused: ({ id, ...input }) => refusedUpdate(id, input),
  });
}

/**
 * Title and description, where two people could overwrite each other. They change on screen only
 * with the answer, because until then the editor holds the text.
 */
export function useSaveIssueTexts() {
  return useIssueWrite({
    mutationFn: ({
      id,
      ...input
    }: { id: string; revision: number } & Pick<IssueInput, "title" | "description">) =>
      completed<IssueInput, IssueDetail>({ kind: "issue", id, change: input }, (filled) =>
        sendUpdate(id, input, filled),
      ),
    patches: () => [],
    answer: (issue) => [patchFromAnswer(issue)],
    silent: true,
  });
}

export interface IssuePlacement {
  id: string;
  /** The issue to follow, or null for the front. Left out, the issue keeps its place. */
  after?: Issue | null;
  status_id?: string;
  /** "" takes the issue out of its sprint. */
  sprint_id?: string;
}

function sendMove({ id, after, ...change }: IssuePlacement) {
  return api.post<Issue>(`/issues/${id}/move`, {
    ...change,
    after_id: after === undefined ? undefined : (after?.id ?? ""),
  } satisfies IssueMove);
}

/** Status, sprint and place in one step. */
export function useMoveIssue() {
  return useIssueWrite({
    mutationFn: sendMove,
    patches: ({ id, after, ...change }, queryClient) => {
      const patch = patchFrom(id, change);
      if (after === undefined) return [patch];
      const neighbour = after && (cachedIssue(queryClient, after.id) ?? after);
      patch.issue.rank = rankAfter(neighbour?.rank ?? "");
      return [patch];
    },
    answer: (issue) => [patchFromAnswer(issue)],
    reload: (issue) => issue.resolved_at !== null,
    refused: (input) => ({
      kind: "issue",
      id: input.id,
      change: { status_id: input.status_id, sprint_id: input.sprint_id },
      send: (filled) => afterFilling(input.id, filled, () => sendMove(input)),
    }),
  });
}

/**
 * Any number of issues, sent in parts. The answer names those that could not be changed, without
 * those that a standard refused: the person is asked for what they lack.
 */
export function useBulkIssues() {
  return useIssueWrite({
    mutationFn: async (input: BulkIssues) => {
      const result: BulkResult = { changed: 0, failed: [] };
      for (let start = 0; start < input.ids.length; start += limits.bulkIssues) {
        const ids = input.ids.slice(start, start + limits.bulkIssues);
        const part = await api.post<BulkResult>("/issues/bulk", { ...input, ids });
        result.changed += part.changed;
        result.failed.push(...part.failed);
      }
      return completeBulk(result, (id) =>
        "change" in input ? refusedUpdate(id, input.change) : null,
      );
    },
    patches: (input, queryClient) =>
      "change" in input
        ? input.ids.map((id) => patchFrom(id, input.change, cachedIssue(queryClient, id)))
        : [],
  });
}

function useIssueAction<Input, Answer>(
  mutationFn: (input: Input) => Promise<Answer>,
  meta?: { silent: boolean },
) {
  const refresh = useRefreshIssues();
  return useMutation({ mutationFn, onSuccess: refresh, meta });
}

/**
 * Moves an issue and its subtasks to the trash. With permanent it removes one from the trash.
 * Like every delete here it is asked for in a ConfirmDialog, which shows the error itself.
 */
export function useDeleteIssue() {
  return useIssueAction(
    (input: { id: string; permanent?: boolean }) =>
      api.delete(`/issues/${input.id}`, { permanent: input.permanent }),
    { silent: true },
  );
}

export function useRestoreIssue() {
  return useIssueAction((id: string) => api.post<Issue>(`/issues/${id}/restore`));
}

/** Moves an issue to another project, where it gets a new key. The dialog shows the error. */
export function useTransferIssue() {
  return useIssueAction(
    ({ id, ...input }: IssueTransfer & { id: string }) =>
      api.post<Issue>(`/issues/${id}/transfer`, input),
    { silent: true },
  );
}

export function useAddIssueLink() {
  return useIssueAction((input: { id: string; kind: IssueLinkKind; target: string }) =>
    api.post<IssueLink>(`/issues/${input.id}/links`, { kind: input.kind, target: input.target }),
  );
}

export function useDeleteIssueLink() {
  return useIssueAction((linkId: string) => api.delete(`/issue-links/${linkId}`));
}

/** Links a wiki page to an issue, or removes the link. */
export function useLinkPage() {
  return useIssueAction((input: { pageId: string; issueId: string; remove?: boolean }) => {
    const path = `/pages/${input.pageId}/issues/${input.issueId}`;
    return input.remove ? api.delete(path) : api.post(path);
  });
}

export function useAgentAction() {
  return useIssueAction(({ id, action }: { id: string; action: "approve" | "resend" }) =>
    completed<IssueInput, Issue>({ kind: "issue", id }, (filled) =>
      afterFilling(id, filled, () => api.post<Issue>(`/issues/${id}/agent/${action}`)),
    ),
  );
}

/** Archives the done issues of a project. The dialog that asks shows the error. */
export function useArchiveDone(projectId: string) {
  return useIssueAction(
    (input: ArchiveDone) =>
      api.post<BulkResult>(`/projects/${projectId}/issues/archive-done`, input),
    { silent: true },
  );
}

/**
 * Moves a whole status to another one. The dialog that asks shows the error. As in a bulk change,
 * the person is asked for what a standard misses.
 */
export function useMoveAll(projectId: string) {
  return useIssueAction(
    async (input: MoveAll) => {
      const result = await api.post<BulkResult>(`/projects/${projectId}/issues/move-all`, input);
      return completeBulk(result, (id) => refusedUpdate(id, { status_id: input.to_status_id }));
    },
    { silent: true },
  );
}

// Time

/** Oldest first. */
export function useTimeEntries(issueId: string) {
  return useQuery({
    queryKey: keys.issueTime(issueId),
    queryFn: ({ signal }) => api.get<TimeEntry[]>(`/issues/${issueId}/time`, undefined, signal),
  });
}

function useTimeChange<Input, Answer>(
  mutationFn: (input: Input) => Promise<Answer>,
  meta?: { silent: boolean },
) {
  const queryClient = useQueryClient();
  return useMutation({
    mutationFn,
    meta,
    // Starting a timer stops the one that runs on another issue.
    onSuccess: () =>
      Promise.all([
        queryClient.invalidateQueries({ queryKey: ["issue"] }),
        queryClient.invalidateQueries({ queryKey: keys.timer }),
      ]),
  });
}

export function useAddTime() {
  return useTimeChange(({ issueId, ...input }: TimeEntryInput & { issueId: string }) =>
    api.post<TimeEntry>(`/issues/${issueId}/time`, input),
  );
}

export function useStopTime() {
  return useTimeChange((id: string) => api.post<TimeEntry>(`/time/${id}/stop`));
}

export function useUpdateTime() {
  return useTimeChange(({ id, ...input }: { id: string; note?: string; seconds?: number }) =>
    api.patch<TimeEntry>(`/time/${id}`, input),
  );
}

export function useDeleteTime() {
  return useTimeChange((id: string) => api.delete(`/time/${id}`), { silent: true });
}

// Files, watching, history

function useIssueChange<Input, Answer>(
  mutationFn: (input: Input) => Promise<Answer>,
  meta?: { silent: boolean },
) {
  const queryClient = useQueryClient();
  return useMutation({
    mutationFn,
    meta,
    // The same issue can be cached by ID and by key.
    onSuccess: () => queryClient.invalidateQueries({ queryKey: ["issue"] }),
  });
}

/** The list of files shows the error. */
export function useUploadFile(issueId: string) {
  return useIssueChange((file: File) => api.upload<StoredFile>(`/issues/${issueId}/files`, file), {
    silent: true,
  });
}

export function useDeleteFile() {
  return useIssueChange((id: string) => api.delete(`/files/${id}`), { silent: true });
}

export function useWatch(issueId: string) {
  return useIssueChange((watch: boolean) =>
    watch ? api.put(`/issues/${issueId}/watch`) : api.delete(`/issues/${issueId}/watch`),
  );
}

const historyPage = 50;

/** Newest first, one page at a time. */
export function useHistory(issueId: string) {
  return useInfiniteQuery({
    queryKey: keys.issueHistory(issueId),
    queryFn: ({ signal, pageParam }) =>
      api.get<HistoryEvent[]>(
        `/issues/${issueId}/history`,
        { limit: historyPage, before: pageParam },
        signal,
      ),
    initialPageParam: "",
    getNextPageParam: (page) => (page.length < historyPage ? undefined : page.at(-1)?.id),
  });
}

// Saved filters

export function useSavedFilters(workspaceId: string) {
  return useQuery({
    queryKey: keys.filters(workspaceId),
    queryFn: ({ signal }) =>
      api.get<SavedFilter[]>(`/workspaces/${workspaceId}/filters`, undefined, signal),
  });
}

export interface SavedFilterInput {
  /** Leave it out to create a new one. */
  id?: string;
  name?: string;
  project_id?: string;
  query?: Record<string, string>;
  is_shared?: boolean;
}

export function useSaveFilter(workspaceId: string) {
  const queryClient = useQueryClient();
  return useMutation({
    mutationFn: ({ id, ...input }: SavedFilterInput) =>
      id
        ? api.patch<SavedFilter>(`/filters/${id}`, input)
        : api.post<SavedFilter>(`/workspaces/${workspaceId}/filters`, input),
    onSuccess: () => queryClient.invalidateQueries({ queryKey: keys.filters(workspaceId) }),
    meta: { silent: true },
  });
}

export function useDeleteFilter(workspaceId: string) {
  const queryClient = useQueryClient();
  return useMutation({
    mutationFn: (id: string) => api.delete(`/filters/${id}`),
    onSuccess: () => queryClient.invalidateQueries({ queryKey: keys.filters(workspaceId) }),
    meta: { silent: true },
  });
}
