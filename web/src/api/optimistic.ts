import {
  hashKey,
  matchQuery,
  notifyManager,
  type QueryClient,
  type QueryFilters,
  type QueryKey,
  useMutation,
  useQueryClient,
} from "@tanstack/react-query";

export type CachePatch = (queryClient: QueryClient) => void;

interface Snapshot {
  queryKey: QueryKey;
  data: unknown;
}

interface PendingEntry {
  apply?: CachePatch;
  optimistic: boolean;
}

interface ScopeQueue {
  filters: readonly QueryFilters[];
  base: Map<string, Snapshot>;
  pending: PendingEntry[];
  replaying: boolean;
  unsubscribe: () => void;
}

const queues = new WeakMap<QueryClient, Map<string, ScopeQueue>>();

function getScopeMap(queryClient: QueryClient): Map<string, ScopeQueue> {
  let map = queues.get(queryClient);
  if (!map) {
    map = new Map();
    queues.set(queryClient, map);
  }
  return map;
}

function captureMissing(queryClient: QueryClient, queue: ScopeQueue) {
  for (const filter of queue.filters) {
    for (const [queryKey, data] of queryClient.getQueriesData(filter)) {
      if (data === undefined) continue;
      const hash = hashKey(queryKey);
      if (!queue.base.has(hash)) queue.base.set(hash, { queryKey, data });
    }
  }
}

function captureCurrent(queryClient: QueryClient, queue: ScopeQueue) {
  for (const filter of queue.filters) {
    for (const [queryKey, data] of queryClient.getQueriesData(filter)) {
      if (data === undefined) continue;
      queue.base.set(hashKey(queryKey), { queryKey, data });
    }
  }
}

function replayPending(queryClient: QueryClient, queue: ScopeQueue) {
  queue.replaying = true;
  try {
    notifyManager.batch(() => {
      for (const { queryKey, data } of queue.base.values()) {
        queryClient.setQueryData(queryKey, data);
      }
      for (const entry of queue.pending) {
        entry.apply?.(queryClient);
      }
    });
  } finally {
    queue.replaying = false;
  }
}

function ensureQueue(
  queryClient: QueryClient,
  scope: string,
  filters: readonly QueryFilters[],
): ScopeQueue {
  const map = getScopeMap(queryClient);
  const existing = map.get(scope);
  if (existing) return existing;

  const queue: ScopeQueue = {
    filters,
    base: new Map(),
    pending: [],
    replaying: false,
    unsubscribe: () => {},
  };
  queue.unsubscribe = queryClient.getQueryCache().subscribe((event) => {
    if (queue.replaying || queue.pending.length === 0) return;
    if (event.type !== "updated" || event.action.type !== "success" || event.action.manual) return;
    if (!queue.filters.some((filter) => matchQuery(filter, event.query))) return;
    if (event.query.state.data === undefined) return;
    queue.base.set(event.query.queryHash, {
      queryKey: event.query.queryKey,
      data: event.query.state.data,
    });
    replayPending(queryClient, queue);
  });
  map.set(scope, queue);
  return queue;
}

function releaseQueueIfIdle(queryClient: QueryClient, scope: string, queue: ScopeQueue) {
  if (queue.pending.length > 0) return;
  queue.unsubscribe();
  getScopeMap(queryClient).delete(scope);
}

export interface OptimisticMutationOptions<TInput, TData> {
  /** Mutations sharing a scope run serially and replay pending patches in click order. */
  scope: string;
  /** Queries canceled on mutate, snapshotted for rollback, and shielded from stale refetches. */
  filters: readonly QueryFilters[];
  mutationFn: (input: TInput) => Promise<TData>;
  /**
   * Returns an idempotent cache patch computed from the passed queryClient, or undefined for
   * non-optimistic calls (such as forms or confirmations) sharing the same hook.
   */
  patch: (input: TInput) => CachePatch | undefined;
  /** Writes the server answer into the base state before replaying later pending patches. */
  applyAnswer?: (queryClient: QueryClient, data: TData, input: TInput) => void;
  /** Queries invalidated once the last pending mutation in the scope settles. */
  invalidate?: readonly QueryKey[];
  meta?: { silent?: boolean; background?: boolean };
}

/**
 * Shared mutation helper that changes cached data at once, restores the previous state on refusal
 * (leaving error reporting to MutationCache or FormError), keeps rapid clicks in order without
 * older answers or reloads flipping the screen back, and invalidates once no newer write is left.
 */
export function useOptimisticMutation<TInput, TData = unknown>(
  options: OptimisticMutationOptions<TInput, TData>,
) {
  const queryClient = useQueryClient();

  const invalidateAll = (keysToInvalidate: readonly QueryKey[]) =>
    Promise.all(keysToInvalidate.map((queryKey) => queryClient.invalidateQueries({ queryKey })));

  return useMutation<TData, Error, TInput, { queue: ScopeQueue; entry: PendingEntry }>({
    scope: { id: options.scope },
    meta: options.meta,
    mutationFn: options.mutationFn,
    onMutate: (input) => {
      const apply = options.patch(input);
      const queue = ensureQueue(queryClient, options.scope, options.filters);
      const entry: PendingEntry = { apply, optimistic: apply !== undefined };
      if (apply) {
        for (const filter of queue.filters) {
          void queryClient.cancelQueries(filter);
        }
        captureMissing(queryClient, queue);
      }
      queue.pending.push(entry);
      if (apply) {
        queue.replaying = true;
        try {
          notifyManager.batch(() => apply(queryClient));
        } finally {
          queue.replaying = false;
        }
      }
      return { queue, entry };
    },
    onSuccess: (data, input, context) => {
      const { queue, entry } = context;
      const index = queue.pending.indexOf(entry);
      if (index !== -1) queue.pending.splice(index, 1);

      queue.replaying = true;
      try {
        notifyManager.batch(() => {
          for (const { queryKey, data: baseData } of queue.base.values()) {
            queryClient.setQueryData(queryKey, baseData);
          }
          if (options.applyAnswer) options.applyAnswer(queryClient, data, input);
          else entry.apply?.(queryClient);
          captureCurrent(queryClient, queue);
          for (const remaining of queue.pending) {
            remaining.apply?.(queryClient);
          }
        });
      } finally {
        queue.replaying = false;
      }

      if (queue.pending.length === 0) {
        releaseQueueIfIdle(queryClient, options.scope, queue);
        const toInvalidate = options.invalidate ?? [];
        if (toInvalidate.length > 0) {
          // Optimistic writes already show their result; waiting would hold up the next queued click.
          if (entry.optimistic) {
            void invalidateAll(toInvalidate);
          } else {
            return invalidateAll(toInvalidate);
          }
        }
      }
      return undefined;
    },
    onError: (_error, _input, context) => {
      if (!context) return;
      const { queue, entry } = context;
      const index = queue.pending.indexOf(entry);
      if (index !== -1) queue.pending.splice(index, 1);

      replayPending(queryClient, queue);
      if (queue.pending.length === 0) {
        releaseQueueIfIdle(queryClient, options.scope, queue);
        const toInvalidate = options.invalidate ?? [];
        if (toInvalidate.length > 0) void invalidateAll(toInvalidate);
      }
    },
  });
}

/** Keeps only defined entries for the given keys; returns undefined when none are set. */
export function pickDefined<T extends object, K extends keyof T>(
  input: T,
  fields: readonly K[],
): Partial<Pick<T, K>> | undefined {
  const result: Partial<Pick<T, K>> = {};
  let count = 0;
  for (const field of fields) {
    if (input[field] !== undefined) {
      result[field] = input[field];
      count += 1;
    }
  }
  return count > 0 ? result : undefined;
}
