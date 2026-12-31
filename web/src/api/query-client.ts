import {
  CancelledError,
  type FetchQueryOptions,
  MutationCache,
  notifyManager,
  type Query,
  QueryCache,
  QueryClient,
  type QueryKey,
  type Updater,
} from "@tanstack/react-query";
import { toast } from "sonner";
import { errorMessage, isErrorShown } from "@/lib/errors";
import { ApiError } from "./client";
import { keepTime, staleTime } from "./freshness";

declare module "@tanstack/react-query" {
  interface Register {
    mutationMeta: {
      /** Set this when the screen shows the error itself. Otherwise it appears as a toast, unless a FormError has it. */
      silent?: boolean;
      /** Set this for writes nobody started directly (such as seen or read marks), so the top bar stays hidden. */
      background?: boolean;
    };
  }
}

/** Only failures that can pass are retried: no connection, or a server error. */
function shouldRetry(failures: number, error: unknown): boolean {
  const temporary = !(error instanceof ApiError) || error.status === 0 || error.status >= 500;
  return temporary && failures < 2;
}

/** What is gone, or closed to this person by now, must not stay on screen. */
function forgetLost(queryCache: QueryCache) {
  queryCache.subscribe((event) => {
    if (event.type !== "updated" || event.action.type !== "error") return;
    const { error } = event.action;
    const lost = error instanceof ApiError && (error.status === 403 || error.status === 404);
    if (!lost || event.query.state.data === undefined) return;
    event.query.setState({ ...event.query.state, data: undefined, dataUpdatedAt: 0 });
  });
}

/** Long enough for a form or a dialog to show the error in its own place. */
const toastDelay = 100;

const guardedCaches = new WeakSet<QueryCache>();

/**
 * Keeps a query's invalidation mark across cancels that revert to `#revertState`
 * (from `cancelQueries` or the last observer leaving while a `signal`-reading fetch runs)
 * until a real server answer arrives (or data is cleared or removed).
 */
export function keepMarks(queryCache: QueryCache) {
  if (guardedCaches.has(queryCache)) return;
  guardedCaches.add(queryCache);
  const marked = new WeakSet<Query>();
  for (const query of queryCache.getAll()) {
    if (query.state.isInvalidated && query.state.data !== undefined) marked.add(query);
  }
  queryCache.subscribe((event) => {
    if (event.type === "added") {
      if (event.query.state.isInvalidated && event.query.state.data !== undefined) {
        marked.add(event.query);
      }
      return;
    }
    if (event.type === "removed") {
      marked.delete(event.query);
      return;
    }
    if (event.type !== "updated") return;
    const { action, query } = event;
    if (action.type === "invalidate" || action.type === "error") {
      if (query.state.data !== undefined) marked.add(query);
    } else if (action.type === "success") {
      marked.delete(query);
    } else if (action.type === "setState") {
      if (query.state.data === undefined) {
        marked.delete(query);
      } else if (marked.has(query) && !query.state.isInvalidated) {
        query.invalidate();
      }
    }
  });
}

export function createQueryClient(): QueryClient {
  const mutationCache = new MutationCache();
  mutationCache.subscribe((event) => {
    if (event.type !== "updated" || event.action.type !== "error") return;
    if (event.mutation.meta?.silent) return;
    const { error } = event.action;
    setTimeout(() => {
      if (!isErrorShown(error)) toast.error(errorMessage(error));
    }, toastDelay);
  });
  const queryCache = new QueryCache();
  keepMarks(queryCache);
  forgetLost(queryCache);
  return new QueryClient({
    defaultOptions: { queries: { staleTime, gcTime: keepTime, retry: shouldRetry } },
    queryCache,
    mutationCache,
  });
}

/** More screens than this do not leave while one answer is on its way. */
const mostAsks = 3;

/**
 * Asks the server, and again when the question was dropped. A screen that waits for the same answer
 * takes the question back when it closes, such as the sign-in form when the language of the account
 * replaces that of the browser. Whoever else waits still needs the answer.
 */
async function ask<T, Key extends QueryKey>(
  client: QueryClient,
  query: FetchQueryOptions<T, Error, T, Key>,
): Promise<T> {
  for (let asked = 1; ; asked++) {
    try {
      return await client.fetchQuery(query);
    } catch (error) {
      if (!(error instanceof CancelledError) || asked === mostAsks) throw error;
    }
  }
}

/**
 * What is known, or the answer of the server. Known data that was marked as stale, such as that kept
 * by the browser, is loaded again behind.
 */
export async function atHand<T, Key extends QueryKey>(
  client: QueryClient,
  query: FetchQueryOptions<T, Error, T, Key>,
): Promise<T> {
  const state = client.getQueryState<T>(query.queryKey);
  if (state?.data === undefined) return ask(client, query);
  if (state.isInvalidated) void client.prefetchQuery(query);
  return state.data;
}

const always = new Set(["instance", "account", "workspaces"]);

/**
 * For the lists of workspaces and projects. When one of them is gone, or closed to the person, what
 * was loaded from it and is not on screen is dropped. It would show for a moment otherwise.
 */
export function dropVanished(
  client: QueryClient,
  queryKey: QueryKey,
  answer: readonly { id: string }[],
) {
  const left = new Set(answer.map((item) => item.id));
  const before = client.getQueryData<{ id: string }[]>(queryKey);
  if (!before?.some((item) => !left.has(item.id))) return;
  client.removeQueries({
    type: "inactive",
    predicate: (query) => !always.has(String(query.queryKey[0])),
  });
}

/**
 * Updates cached data in place without clearing its invalidation mark or advancing dataUpdatedAt.
 * Use for partial writes (such as placing one item into a list or an optimistic field change),
 * where only a full server response for the query should mark it fresh.
 */
export function patchQueryData<T>(
  queryClient: QueryClient,
  queryKey: QueryKey,
  updater: Updater<T | undefined, T | undefined>,
): T | undefined {
  keepMarks(queryClient.getQueryCache());
  const query = queryClient.getQueryCache().find({ queryKey, exact: true });
  if (!query || query.state.data === undefined) {
    return queryClient.setQueryData<T>(queryKey, updater);
  }
  const { data, dataUpdatedAt, isInvalidated } = query.state;
  const next =
    typeof updater === "function"
      ? (updater as (input: T | undefined) => T | undefined)(data as T)
      : updater;
  if (next === undefined) return undefined;
  if (Object.is(next, data)) return data as T;
  return notifyManager.batch(() => {
    const written = queryClient.setQueryData<T>(queryKey, next, { updatedAt: dataUpdatedAt });
    if (isInvalidated && written !== undefined) {
      void queryClient.invalidateQueries({ queryKey, exact: true, refetchType: "none" });
    }
    return written;
  });
}

export const queryClient = createQueryClient();
