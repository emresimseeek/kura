import {
  keepPreviousData,
  type QueryClient,
  queryOptions,
  useInfiniteQuery,
  useMutation,
  useQuery,
  useQueryClient,
} from "@tanstack/react-query";
import { api, isApiError } from "./client";
import {
  askToComplete,
  askWhenDue,
  beganUndated,
  completeBulk,
  completed,
  mergeIssueInput,
  type Refused,
} from "./completion";
import { isLive } from "./freshness";
import {
  applyPatch,
  cachedIssue,
  compareRank,
  type DetailPart,
  forgetBeforeWrite,
  inverse,
  listedIssue,
  type Patch,
  patchDetail,
  patchFromAnswer,
  patchList,
  pending,
  placeIssue,
  rememberBeforeWrite,
  settleBeforeWrite,
} from "./issue-cache";
import { keys } from "./keys";
import {
  type Change,
  keepChange,
  newChange,
  type Told,
  takeChange,
  tellChange,
  tellTrashed,
  thisChange,
} from "./last-change";
import { limits } from "./limits";
import { useOptimisticMutation } from "./optimistic";
import { projectQuery } from "./projects";
import { patchQueryData } from "./query-client";
import type {
  ArchiveDone,
  BulkIssues,
  BulkResult,
  Handover,
  HandoverInput,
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
  NewIssue,
  PinnedFilter,
  ProjectDetail,
  ProjectLink,
  Question,
  SavedFilter,
  SimilarIssue,
  StoredFile,
  TimeEntry,
  TimeEntryInput,
  Undone,
} from "./types";

export { compareRank };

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

/**
 * Asks when an issue is due that a change of status has just begun. For issues from before its
 * project wanted dates the server demands this only from keys. was is the status it had before.
 */
async function beginWork(queryClient: QueryClient, id: string, was: string) {
  const issue = cachedIssue(queryClient, id);
  if (!issue || issue.due_date !== null || issue.status_id === was) return;
  const project = await queryClient.ensureQueryData(projectQuery(issue.project_id));
  if (!beganUndated(project, issue, was)) return;
  askWhenDue({ kind: "issue", id, send: (filled) => sendUpdate(id, filled) });
}

interface Written {
  patches: Patch[];
  undo: Patch[];
  /** The issues that were not finished before. */
  open: string[];
  /** Those that already were as the change makes them. */
  same: string[];
}

/** Whether a change leaves an issue as it was, apart from its place in the order. */
function changesNothing({ issue, detail }: Patch, before: Patch): boolean {
  const was = { ...before.issue, ...before.detail };
  return Object.entries({ ...issue, ...detail }).every(
    ([name, value]) =>
      name === "rank" || JSON.stringify(value) === JSON.stringify(was[name as keyof typeof was]),
  );
}

/** Which change of the person a write belongs to, by its input. */
const changes = new WeakMap<object, Change>();

/**
 * A change that shows at once and is taken back when it fails. Writes run one after the other,
 * because a move may refer to the place of the issue moved just before.
 */
function useIssueWrite<Input extends object, Answer>(options: {
  mutationFn: (input: Input, change: Change) => Promise<Answer>;
  patches: (input: Input, queryClient: QueryClient) => Patch[];
  answer?: (answer: Answer) => Patch[];
  /** Loads the lists again although the answer is known, because it does not tell everything. */
  reload?: (answer: Answer) => boolean;
  /** How to send it again when a standard refuses it. The change is taken back until then. */
  refused?: (input: Input) => Refused;
  /** The issues that stayed as they were although the request went through. */
  unchanged?: (answer: Answer) => string[];
  /** What to say about it, so that it can be taken back. */
  told?: (answer: Answer, input: Input, open: string[]) => Told;
  /** Runs right before a failed optimistic write is rolled back in the cache. */
  onBeforeRollback?: (id: string) => void;
  silent?: boolean;
  background?: boolean;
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
    mutationFn: (input) => options.mutationFn(input, changes.get(input) ?? newChange()),
    scope: { id: "issues" },
    meta: { silent: options.silent, background: options.background },
    onMutate: (input) => {
      changes.set(input, thisChange());
      const patches = options.patches(input, queryClient);
      const undo = patches.map((patch) => inverse(queryClient, patch));
      const same = patches.flatMap((patch, index) => {
        const before = undo[index];
        return before && changesNothing(patch, before) ? [patch.id] : [];
      });
      const open = patches.flatMap(({ id }) =>
        cachedIssue(queryClient, id)?.resolved_at === null ? [id] : [],
      );
      for (const patch of patches) {
        if (isLive()) rememberBeforeWrite(patch.id, cachedIssue(queryClient, patch.id));
        pending.add(patch);
        applyPatch(queryClient, patch);
      }
      return { patches, undo, open, same };
    },
    onError: (error, input, written) => {
      if (written && options.onBeforeRollback) {
        for (const { id } of written.undo) options.onBeforeRollback(id);
      }
      if (written) {
        settle(written, written.undo);
        for (const { id } of written.patches) {
          if (![...pending].some((patch) => patch.id === id)) forgetBeforeWrite(id);
        }
      }
      if (options.refused) askToComplete(error, options.refused(input));
      void queryClient.invalidateQueries({ queryKey: ["issues"] });
      void queryClient.invalidateQueries({ queryKey: ["issue"] });
    },
    onSuccess: (answer, input, written) => {
      const change = changes.get(input);
      if (change && options.told) {
        const { ids = [], ...told } = options.told(answer, input, written.open);
        tellChange(change, { ...told, ids: ids.filter((id) => !written.same.includes(id)) });
      }
      const known = options.answer?.(answer);
      settle(written, known ?? []);
      if (known && isLive()) {
        for (const result of known) {
          if (typeof result.issue.updated_at === "number") {
            settleBeforeWrite(result.id, result.issue.updated_at);
          }
        }
      }
      const unchanged = options.unchanged?.(answer) ?? [];
      for (const { id, issue } of written.undo) {
        if (!issue.status_id || unchanged.includes(id)) continue;
        // Nothing depends on the question, so it is no problem when it cannot be asked.
        beginWork(queryClient, id, issue.status_id).catch(() => undefined);
      }
      // The answer is already in place, and a live message brings what else has changed.
      if (known && isLive()) return;
      void queryClient.invalidateQueries({
        queryKey: ["issues"],
        refetchType: known && !options.reload?.(answer) ? "none" : "active",
      });
      void queryClient.invalidateQueries({ queryKey: ["issue"] });
    },
  });
}

// Reading

/** Lists for a text that is being typed are many and seldom needed again. */
const searchedTime = 5 * 60_000;

export function issueListQuery(workspaceId: string, query: IssueQuery) {
  return queryOptions({
    ...(query.q && { gcTime: searchedTime }),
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
    queryFn: async ({ client, queryKey, signal }) => {
      const asked = client.getQueryData<IssueDetail>(queryKey)?.revision;
      const answer = await api.get<IssueDetail>(
        `/issues/${encodeURIComponent(ref)}`,
        { workspace_id: isKey ? workspaceId : undefined },
        signal,
      );
      // A save answered while this was on its way is newer, and the answer would take it back. Only
      // what arrived meanwhile counts, so a server that was put back to an older state is believed.
      const held = client.getQueryData<IssueDetail>(queryKey);
      const newer = held && held.revision !== asked && held.revision > answer.revision;
      const detail = [...pending].reduce(patchDetail, newer ? held : answer);
      // The same issue is asked for by its ID, and it brings its web addresses along.
      if (isKey) client.setQueryData(keys.issue(detail.id), detail);
      client.setQueryData(keys.issueUrls(detail.id), detail.urls);
      return detail;
    },
  });
}

/** What the lists know of an issue, for the moment until the rest of it is there. */
function fromLists(
  queryClient: QueryClient,
  workspaceId: string,
  ref: string,
): IssueDetail | undefined {
  const found = listedIssue(queryClient, workspaceId, ref);
  if (!found) return undefined;
  const parent = found.parent_id && cachedIssue(queryClient, found.parent_id);
  return {
    description: "",
    imported_name: null,
    urls: [],
    code: [],
    release_ids: [],
    links: [],
    children: [],
    pages: [],
    files: [],
    watching: false,
    seconds_spent: 0,
    seconds_taken: null,
    handover: null,
    handover_count: 0,
    question: null,
    plan: null,
    run: null,
    run_count: 0,
    stop: null,
    github: null,
    outside: false,
    review: null,
    error: null,
    ...found,
    parent: parent || null,
  };
}

/**
 * One issue. Until its answer is there, isPlaceholderData says that only what lists hold is known:
 * then the texts and everything around the issue are missing, not empty.
 */
export function useIssue(workspaceId: string, ref: string | undefined) {
  const queryClient = useQueryClient();
  return useQuery({
    ...issueQuery(workspaceId, ref ?? ""),
    enabled: Boolean(ref),
    placeholderData: () => (ref ? fromLists(queryClient, workspaceId, ref) : undefined),
  });
}

/** Which issues of a project block, duplicate or relate to each other. */
export function useProjectLinks(workspaceId: string, projectId: string) {
  return useQuery({
    queryKey: keys.issueLinks(workspaceId, projectId),
    queryFn: ({ signal }) =>
      api.get<ProjectLink[]>(`/projects/${projectId}/issue-links`, undefined, signal),
  });
}

// Writing

function useRefreshIssues(extraKeys: readonly (readonly string[])[] = []) {
  const queryClient = useQueryClient();
  return () =>
    Promise.all(
      [["issues"], ["issue"], ["page"], ["workspace"], ...extraKeys].map((queryKey) =>
        queryClient.invalidateQueries({ queryKey }),
      ),
    );
}

/** The form shows the error itself, so there is no toast. */
export function useCreateIssue() {
  const queryClient = useQueryClient();
  const refresh = useRefreshIssues();
  return useMutation({
    mutationFn: ({ projectId, ...input }: IssueCreate & { projectId: string }) =>
      api.post<NewIssue>(`/projects/${projectId}/issues`, input),
    onSuccess: (issue) => {
      queryClient.setQueryData(keys.issue(issue.id), issue);
      const project = queryClient.getQueryData<ProjectDetail>(keys.project(issue.project_id));
      if (!project || !isLive()) return refresh();
      // Shown at once. Wait only for lists whose filters or order need the server.
      const { unsure } = placeIssue(queryClient, project.workspace_id, issue);
      return Promise.all(
        unsure.map((queryKey) => queryClient.invalidateQueries({ queryKey, exact: true })),
      );
    },
    meta: { silent: true },
  });
}

export type IssueUpdate = IssueInput & { id: string };

function sendUpdate(id: string, input: IssueInput, filled?: IssueInput, change?: Change) {
  return api.patch<IssueDetail>(`/issues/${id}`, mergeIssueInput(input, filled), change);
}

/** Small changes need no word. To finish or to archive an issue takes it off the screen. */
const toldOf = (issue: Issue, finished: boolean, archived?: boolean): Told => ({
  ids: [issue.id],
  name: issue.key,
  did: archived ? "archived" : finished && issue.resolved_at ? "finished" : undefined,
});

/** Together with a change of several issues it is one change, which is taken back as a whole. */
const refusedUpdate = (id: string, input: IssueInput, change = newChange()): Refused => ({
  kind: "issue",
  id,
  change: input,
  send: async (filled) => {
    const issue = await sendUpdate(id, input, filled, change);
    tellChange(change, toldOf(issue, input.status_id !== undefined));
    return issue;
  },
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
export function useUpdateIssue(options?: { onBeforeRollback?: (id: string) => void }) {
  return useIssueWrite({
    onBeforeRollback: options?.onBeforeRollback,
    mutationFn: ({ id, ...input }: IssueUpdate, change) => sendUpdate(id, input, undefined, change),
    patches: ({ id, ...input }, queryClient) => [
      patchFrom(id, input, cachedIssue(queryClient, id)),
    ],
    answer: (issue) => [patchFromAnswer(issue)],
    // The next issue of a series was created.
    reload: (issue) => issue.resolved_at !== null,
    refused: ({ id, ...input }) => refusedUpdate(id, input),
    told: (issue, input, open) => toldOf(issue, open.includes(issue.id), input.archived),
  });
}

/**
 * Title and description, where two people could overwrite each other. They change on screen only
 * with the answer, because until then the editor holds the text.
 */
export function useSaveIssueTexts(options: { background?: boolean } = {}) {
  return useIssueWrite({
    mutationFn: ({
      id,
      ...input
    }: { id: string; revision: number } & Pick<IssueInput, "title" | "description">) =>
      completed<IssueInput, IssueDetail>(
        { kind: "issue", id, change: input },
        (filled) => sendUpdate(id, input, filled),
        { background: options.background },
      ),
    patches: () => [],
    answer: (issue) => [patchFromAnswer(issue)],
    silent: true,
    background: options.background,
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

function sendMove({ id, after, ...input }: IssuePlacement, change?: Change) {
  const move: IssueMove = {
    ...input,
    after_id: after === undefined ? undefined : (after?.id ?? ""),
  };
  return api.post<Issue>(`/issues/${id}/move`, move, change);
}

/** Status, sprint and place in one step. */
export function useMoveIssue(options?: { onBeforeRollback?: (id: string) => void }) {
  return useIssueWrite({
    onBeforeRollback: options?.onBeforeRollback,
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
      send: async (filled) => {
        const { id, after, ...values } = input;
        const change = newChange();
        let issue: Issue;
        if (Object.keys(filled).length === 0) issue = await sendMove(input, change);
        else {
          // What was filled in belongs to the change of status, so both are one request.
          issue = await sendUpdate(id, values, filled, change);
          if (after !== undefined) issue = await sendMove({ id, after }, change);
        }
        tellChange(change, toldOf(issue, values.status_id !== undefined));
        return issue;
      },
    }),
    told: (issue, _input, open) => toldOf(issue, open.includes(issue.id)),
  });
}

/**
 * Any number of issues, sent in parts. The answer names those that could not be changed, without
 * those that a standard refused: the person is asked for what they lack.
 */
export function useBulkIssues() {
  const queryClient = useQueryClient();
  const nameOf = ([id, ...others]: string[]) =>
    id && others.length === 0 ? cachedIssue(queryClient, id)?.key : undefined;
  return useIssueWrite({
    mutationFn: async (input: BulkIssues, change) => {
      const result: BulkResult = { changed: 0, failed: [] };
      for (let start = 0; start < input.ids.length; start += limits.bulkIssues) {
        const ids = input.ids.slice(start, start + limits.bulkIssues);
        const part = await api.post<BulkResult>("/issues/bulk", { ...input, ids }, change);
        result.changed += part.changed;
        result.failed.push(...part.failed);
      }
      return completeBulk(result, (id) =>
        "change" in input ? refusedUpdate(id, input.change, change) : null,
      );
    },
    patches: (input, queryClient) =>
      "change" in input
        ? input.ids.map((id) => patchFrom(id, input.change, cachedIssue(queryClient, id)))
        : [],
    unchanged: (result) => result.unchanged,
    told: ({ unchanged }, input) => {
      const ids = input.ids.filter((id) => !unchanged.includes(id));
      const action = "action" in input ? input.action : undefined;
      if (action === "delete") tellTrashed(ids, nameOf(ids));
      return { ids, name: nameOf(ids), did: action === "archive" ? "archived" : undefined };
    },
  });
}

export function useIssueAction<Input, Answer>(
  mutationFn: (input: Input, change: Change) => Promise<Answer>,
  {
    told,
    extraKeys,
    ...meta
  }: {
    silent?: boolean;
    told?: (answer: Answer, input: Input) => Told;
    extraKeys?: readonly (readonly string[])[];
  } = {},
) {
  const refresh = useRefreshIssues(extraKeys);
  const onError = (error: Error) => {
    // Somebody else was first, so what the screen offers is old.
    if (isApiError(error) && [403, 404, 409].includes(error.status)) void refresh();
  };
  return useMutation({
    mutationFn: async (input: Input) => {
      const change = newChange();
      const answer = await mutationFn(input, change);
      if (told) tellChange(change, told(answer, input));
      return answer;
    },
    onSuccess: refresh,
    onError,
    meta,
  });
}

/**
 * Moves an issue and its subtasks to the trash. With permanent it removes one from the trash.
 * Like every delete here it is asked for in a ConfirmDialog, which shows the error itself.
 */
export function useDeleteIssue() {
  const queryClient = useQueryClient();
  return useIssueAction(
    async ({ id, permanent }: { id: string; permanent?: boolean }) => {
      const name = cachedIssue(queryClient, id)?.key;
      await api.delete(`/issues/${id}`, { permanent });
      if (!permanent) tellTrashed([id], name);
    },
    { silent: true },
  );
}

export function useRestoreIssue() {
  return useIssueAction((id: string) => api.post<Issue>(`/issues/${id}/restore`));
}

/** The server takes back this many changes at once. */
const undoneAtOnce = 20;

/** What came back, and what stays as it is with the reason. */
export interface TakenBack extends Undone {
  change: Change;
}

/**
 * Takes the last change of the person back, or the given one. Waits for changes that are on their
 * way. Null when there is nothing. A failure is shown as a toast by the query client.
 */
export function useUndo() {
  const refresh = useRefreshIssues();
  return useMutation({
    scope: { id: "issues" },
    mutationFn: async (given: Change | undefined): Promise<TakenBack | null> => {
      const change = await takeChange(given);
      if (!change) return null;
      const result: TakenBack = { change, changed: [], skipped: [] };
      const { trashed, actions } = change;
      const left = [...(trashed.length > 0 ? trashed : actions)];
      try {
        while (left.length > 0) {
          if (trashed.length > 0) {
            const ids = left.slice(0, limits.bulkIssues);
            const { failed } = await api.post<BulkResult>("/issues/bulk", {
              ids,
              action: "restore",
            } satisfies BulkIssues);
            const lost = new Set(failed.map(({ id }) => id));
            for (const id of ids) {
              if (lost.has(id)) {
                result.skipped.push({ id: "", key: "", field: "", reason: "gone", by: null });
              } else {
                result.changed.push({ id, key: change.name ?? "", fields: [] });
              }
            }
            left.splice(0, ids.length);
          } else {
            const ids = left.slice(-undoneAtOnce);
            const part = await api.post<Undone>("/undo", { action_ids: ids });
            result.changed.push(...part.changed);
            result.skipped.push(...part.skipped);
            left.splice(-ids.length);
          }
        }
      } catch (error) {
        const rest = trashed.length > 0 ? { trashed: left } : { actions: left };
        keepChange({ ...change, ...rest });
        throw error;
      }
      return result;
    },
    onSettled: () => void refresh(),
  });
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

/** Links an issue to the one that says the same and goes on, and finishes it in the same step. */
export function useCloseDuplicate() {
  return useIssueAction((input: { id: string; of: string }) =>
    api.post<IssueLink>(`/issues/${input.id}/links`, {
      kind: "duplicates",
      target: input.of,
      close: true,
    }),
  );
}

/**
 * Up to three open issues with a title like this one. It is only a hint, so a failure stays silent,
 * and the previous ones stay while the title changes.
 */
export function useSimilarIssues(projectId: string, title: string, except?: string) {
  return useQuery({
    queryKey: keys.similar(projectId, title, except),
    queryFn: ({ signal }) =>
      api.get<SimilarIssue[]>(`/projects/${projectId}/similar`, { title, except }, signal),
    enabled: title.length > 2,
    placeholderData: (previous, query) =>
      title.length > 2 && query?.queryKey[1] === projectId ? previous : undefined,
  });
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

/** Lets an agent start, asks it to start again, or takes the issue away from it. */
export type AgentAction = "approve" | "resend" | "take-back";

export function useAgentAction() {
  return useIssueAction(({ id, action }: { id: string; action: AgentAction }) =>
    completed<IssueInput, Issue>({ kind: "issue", id }, (filled) =>
      afterFilling(id, filled, () => api.post<Issue>(`/issues/${id}/agent/${action}`)),
    ),
  );
}

/** Answers or asks back on a question, or corrects an agent's answer. */
export function useAnswerQuestion() {
  return useIssueAction(
    ({ id, answer, ask_back }: { id: string; answer: string; ask_back?: boolean }) =>
      api.post<Question>(
        `/questions/${id}/answer`,
        ask_back ? { answer, ask_back: true } : { answer },
      ),
    { extraKeys: [["talks"], ["question"]] },
  );
}

/** Adds news to a question. It neither asks nor answers, and works after the answer too. */
export function useNoteOnQuestion() {
  return useIssueAction(
    async ({ id, text, onSaved }: { id: string; text: string; onSaved?: () => void }) => {
      const answer = await api.post<Question>(`/questions/${id}/note`, { text });
      onSaved?.();
      return answer;
    },
    { extraKeys: [["talks"], ["question"]] },
  );
}

/** Marks an open question seen once when the person who may answer really has it in view. */
export function useMarkQuestionSeen() {
  const queryClient = useQueryClient();
  return useMutation({
    mutationFn: (id: string) => api.post<Question>(`/questions/${id}/seen`),
    onSuccess: (updated) => {
      if ((!updated.seen_at && !updated.receivers?.some((r) => r.seen_at)) || isLive()) return;
      void queryClient.invalidateQueries({ queryKey: ["issue"] });
      void queryClient.invalidateQueries({ queryKey: ["talks"] });
      void queryClient.invalidateQueries({ queryKey: ["workspace"] });
    },
    meta: { silent: true, background: true },
  });
}

/** Archives the done issues of a project. The dialog that asks shows the error. */
export function useArchiveDone(projectId: string) {
  return useIssueAction(
    (input: ArchiveDone, change) =>
      api.post<BulkResult>(`/projects/${projectId}/issues/archive-done`, input, change),
    { silent: true, told: ({ changed }) => ({ count: changed, did: "archived" }) },
  );
}

/**
 * Moves a whole status to another one. The dialog that asks shows the error. As in a bulk change,
 * the person is asked for what a standard misses.
 */
export function useMoveAll(projectId: string) {
  return useIssueAction(
    async (input: MoveAll, change) => {
      const path = `/projects/${projectId}/issues/move-all`;
      const result = await api.post<BulkResult>(path, input, change);
      return completeBulk(result, (id) =>
        refusedUpdate(id, { status_id: input.to_status_id }, change),
      );
    },
    { silent: true, told: ({ changed }) => ({ count: changed }) },
  );
}

// Time

/** Oldest first. */
export function timeQuery(issueId: string) {
  return queryOptions({
    queryKey: keys.issueTime(issueId),
    queryFn: ({ signal }) => api.get<TimeEntry[]>(`/issues/${issueId}/time`, undefined, signal),
  });
}

export function useTimeEntries(issueId: string) {
  return useQuery(timeQuery(issueId));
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

/** Newest first. */
export function useHandovers(issueId: string) {
  return useQuery({
    queryKey: keys.issueHandovers(issueId),
    queryFn: ({ signal }) => api.get<Handover[]>(`/issues/${issueId}/handovers`, undefined, signal),
  });
}

/** The form shows the error. */
export function useAddHandover(issueId: string) {
  return useIssueChange(
    (handover: HandoverInput) => api.patch<IssueDetail>(`/issues/${issueId}`, { handover }),
    { silent: true },
  );
}

export function useWatch(issueId: string) {
  return useOptimisticMutation<boolean>({
    scope: `issue-watch:${issueId}`,
    filters: [
      {
        queryKey: ["issue"],
        predicate: (query) =>
          query.queryKey.length === 2 &&
          (query.state.data as IssueDetail | undefined)?.id === issueId,
      },
    ],
    mutationFn: (watch) =>
      watch ? api.put(`/issues/${issueId}/watch`) : api.delete(`/issues/${issueId}/watch`),
    fields: (watching, draft) => {
      draft.setAll<IssueDetail>(
        { queryKey: ["issue"] },
        { watching },
        (data, queryKey) => queryKey.length === 2 && data.id === issueId,
      );
    },
    invalidate: [["issue"]],
  });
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

export function filtersQuery(workspaceId: string) {
  return queryOptions({
    queryKey: keys.filters(workspaceId),
    queryFn: ({ signal }) =>
      api.get<SavedFilter[]>(`/workspaces/${workspaceId}/filters`, undefined, signal),
  });
}

export function useSavedFilters(workspaceId: string) {
  return useQuery(filtersQuery(workspaceId));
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

/** The filters in the sidebar of the person, in their own order. */
export function pinnedFiltersQuery(workspaceId: string) {
  return queryOptions({
    queryKey: keys.pinnedFilters(workspaceId),
    queryFn: ({ signal }) =>
      api.get<PinnedFilter[]>(`/workspaces/${workspaceId}/pinned-filters`, undefined, signal),
  });
}

export function usePinnedFilters(workspaceId: string) {
  return useQuery(pinnedFiltersQuery(workspaceId));
}

/** How many filters a person can pin in one workspace. */
export const mostPinned = 8;

/** Pins a filter, or moves it behind another pinned one, with "" to the front. */
export function usePinFilter(workspaceId: string) {
  return useOptimisticMutation<{ id: string; afterId?: string }>({
    scope: `pinned-filters:${workspaceId}`,
    filters: [{ queryKey: keys.pinnedFilters(workspaceId), exact: true }],
    mutationFn: ({ id, afterId }) => api.put(`/filters/${id}/pin`, { after_id: afterId }),
    patch:
      ({ id, afterId }) =>
      (queryClient) => {
        const current = queryClient.getQueryData<PinnedFilter[]>(keys.pinnedFilters(workspaceId));
        if (!current) return;
        const existing = current.find((item) => item.id === id);
        if (afterId !== undefined) {
          if (!existing) return;
          const rest = current.filter((item) => item.id !== id);
          const at = afterId === "" ? 0 : rest.findIndex((item) => item.id === afterId) + 1;
          const next = [...rest];
          next.splice(at === 0 && afterId !== "" ? next.length : at, 0, existing);
          patchQueryData(queryClient, keys.pinnedFilters(workspaceId), next);
          return;
        }
        if (existing) return;
        const saved = queryClient
          .getQueryData<SavedFilter[]>(keys.filters(workspaceId))
          ?.find((item) => item.id === id);
        if (!saved) return;
        patchQueryData(queryClient, keys.pinnedFilters(workspaceId), [
          ...current,
          { ...saved, count: null },
        ]);
      },
    invalidate: [keys.pinnedFilters(workspaceId)],
  });
}

export function useUnpinFilter(workspaceId: string) {
  return useOptimisticMutation<string>({
    scope: `pinned-filters:${workspaceId}`,
    filters: [{ queryKey: keys.pinnedFilters(workspaceId), exact: true }],
    mutationFn: (id) => api.delete(`/filters/${id}/pin`),
    patch: (id) => (queryClient) => {
      patchQueryData<PinnedFilter[]>(queryClient, keys.pinnedFilters(workspaceId), (old) =>
        old?.filter((item) => item.id !== id),
      );
    },
    invalidate: [keys.pinnedFilters(workspaceId)],
  });
}
