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
import { withKeepalive } from "./client";
import { patchQueryData } from "./query-client";

export type CachePatch = (queryClient: QueryClient) => void;

const missing = Symbol("missing");

interface Snapshot {
  queryKey: QueryKey;
  data: unknown;
}

interface SlotOp {
  filter: QueryFilters;
  slot: string;
  read: (data: unknown, queryKey: QueryKey) => unknown;
  write: (data: unknown, value: unknown, queryKey: QueryKey) => unknown;
  match?: (data: unknown, queryKey: QueryKey) => boolean;
  value: unknown;
}

interface SlotState {
  queryKey: QueryKey;
  read: (data: unknown, queryKey: QueryKey) => unknown;
  write: (data: unknown, value: unknown, queryKey: QueryKey) => unknown;
  match?: (data: unknown, queryKey: QueryKey) => boolean;
  value: unknown;
}

export interface OptimisticDraft {
  /** Updates fields on a single cached object query without overwriting unrelated fields. */
  set<T extends object>(queryKey: QueryKey, fields: Partial<T>): void;
  /** Updates fields on every cached object query matching filter (and optional guard). */
  setAll<T extends object>(
    filter: QueryFilters,
    fields: Partial<T>,
    match?: (data: T, queryKey: QueryKey) => boolean,
  ): void;
  /** Updates fields on one item matched by id inside a cached array query. */
  setItem<T extends { id: string }>(queryKey: QueryKey, id: string, fields: Partial<T>): void;
  /** Updates fields on one item matched by id inside every matching cached array query. */
  setAllItems<T extends { id: string }>(filter: QueryFilters, id: string, fields: Partial<T>): void;
  /** Updates a custom slot inside matching cached queries without overwriting unrelated data. */
  setAllSlots<TData, TValue>(
    filter: QueryFilters,
    slot: string,
    read: (data: TData, queryKey: QueryKey) => TValue | undefined,
    write: (data: TData, value: TValue, queryKey: QueryKey) => TData,
    value: TValue,
  ): void;
}

function createDraft(): { draft: OptimisticDraft; ops: SlotOp[] } {
  const ops: SlotOp[] = [];
  const pushObjectFields = <T extends object>(
    filter: QueryFilters,
    fields: Partial<T>,
    match?: (data: T, queryKey: QueryKey) => boolean,
  ) => {
    const guard = match
      ? (data: unknown, queryKey: QueryKey) => match(data as T, queryKey)
      : undefined;
    for (const [field, value] of Object.entries(fields)) {
      if (value === undefined) continue;
      ops.push({
        filter,
        slot: `field:${field}`,
        match: guard,
        read: (data) =>
          typeof data === "object" && data !== null && field in data
            ? (data as Record<string, unknown>)[field]
            : missing,
        write: (data, next) => {
          if (typeof data !== "object" || data === null) return data;
          const record = data as Record<string, unknown>;
          return Object.is(record[field], next) ? data : { ...record, [field]: next };
        },
        value,
      });
    }
  };
  const pushItemFields = <T extends { id: string }>(
    filter: QueryFilters,
    id: string,
    fields: Partial<T>,
  ) => {
    for (const [field, value] of Object.entries(fields)) {
      if (value === undefined) continue;
      ops.push({
        filter,
        slot: `item:${id}:${field}`,
        read: (data) => {
          if (!Array.isArray(data)) return missing;
          const item = data.find((entry) => entry?.id === id) as
            | Record<string, unknown>
            | undefined;
          return item && field in item ? item[field] : missing;
        },
        write: (data, next) => {
          if (!Array.isArray(data)) return data;
          const index = data.findIndex((entry) => entry?.id === id);
          if (index === -1) return data;
          const current = data[index] as Record<string, unknown>;
          if (Object.is(current[field], next)) return data;
          const copy = data.slice();
          copy[index] = { ...current, [field]: next };
          return copy;
        },
        value,
      });
    }
  };
  const draft: OptimisticDraft = {
    set: (queryKey, fields) => pushObjectFields({ queryKey, exact: true }, fields),
    setAll: (filter, fields, match) => pushObjectFields(filter, fields, match),
    setItem: (queryKey, id, fields) => pushItemFields({ queryKey, exact: true }, id, fields),
    setAllItems: (filter, id, fields) => pushItemFields(filter, id, fields),
    setAllSlots: <TData, TValue>(
      filter: QueryFilters,
      slot: string,
      read: (data: TData, queryKey: QueryKey) => TValue | undefined,
      write: (data: TData, value: TValue, queryKey: QueryKey) => TData,
      value: TValue,
    ) => {
      ops.push({
        filter,
        slot,
        read: (data, queryKey) => {
          const found = read(data as TData, queryKey);
          return found === undefined ? missing : found;
        },
        write: (data, next, queryKey) => write(data as TData, next as TValue, queryKey),
        value,
      });
    },
  };
  return { draft, ops };
}

interface PendingEntry {
  apply?: CachePatch;
  ops?: SlotOp[];
  optimistic: boolean;
}

interface ScopeQueue {
  mode: "snapshot" | "slots";
  filters: readonly QueryFilters[];
  base: Map<string, Snapshot>;
  baseSlots: Map<string, SlotState>;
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

function captureMissingSlots(
  queryClient: QueryClient,
  queue: ScopeQueue,
  ops: readonly SlotOp[],
  targetHash?: string,
) {
  for (const op of ops) {
    for (const [queryKey, data] of queryClient.getQueriesData(op.filter)) {
      if (data === undefined) continue;
      const queryHash = hashKey(queryKey);
      if (targetHash && queryHash !== targetHash) continue;
      if (op.match && !op.match(data, queryKey)) continue;
      const slotKey = `${queryHash}\0${op.slot}`;
      if (queue.baseSlots.has(slotKey)) continue;
      const current = op.read(data, queryKey);
      if (current === missing) continue;
      queue.baseSlots.set(slotKey, {
        queryKey,
        read: op.read,
        write: op.write,
        match: op.match,
        value: current,
      });
    }
  }
}

function applyOps(queryClient: QueryClient, ops: readonly SlotOp[], targetHash?: string) {
  for (const op of ops) {
    for (const [queryKey, data] of queryClient.getQueriesData(op.filter)) {
      if (data === undefined) continue;
      if (targetHash && hashKey(queryKey) !== targetHash) continue;
      if (op.match && !op.match(data, queryKey)) continue;
      const next = op.write(data, op.value, queryKey);
      if (next !== data) patchQueryData(queryClient, queryKey, next);
    }
  }
}

function restoreBaseSlots(queryClient: QueryClient, queue: ScopeQueue) {
  for (const slotState of queue.baseSlots.values()) {
    const data = queryClient.getQueryData(slotState.queryKey);
    if (data === undefined) continue;
    if (slotState.match && !slotState.match(data, slotState.queryKey)) continue;
    const next = slotState.write(data, slotState.value, slotState.queryKey);
    if (next !== data) patchQueryData(queryClient, slotState.queryKey, next);
  }
}

function refreshBaseSlots(queryClient: QueryClient, queue: ScopeQueue) {
  for (const slotState of queue.baseSlots.values()) {
    const data = queryClient.getQueryData(slotState.queryKey);
    if (data === undefined) continue;
    if (slotState.match && !slotState.match(data, slotState.queryKey)) continue;
    const current = slotState.read(data, slotState.queryKey);
    if (current !== missing) slotState.value = current;
  }
}

function replayPending(queryClient: QueryClient, queue: ScopeQueue) {
  queue.replaying = true;
  try {
    notifyManager.batch(() => {
      if (queue.mode === "slots") {
        restoreBaseSlots(queryClient, queue);
        for (const entry of queue.pending) {
          if (entry.ops) applyOps(queryClient, entry.ops);
        }
        return;
      }
      for (const { queryKey, data } of queue.base.values()) {
        patchQueryData(queryClient, queryKey, data);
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
  mode: "snapshot" | "slots",
  filters: readonly QueryFilters[],
): ScopeQueue {
  const map = getScopeMap(queryClient);
  const existing = map.get(scope);
  if (existing) return existing;

  const queue: ScopeQueue = {
    mode,
    filters,
    base: new Map(),
    baseSlots: new Map(),
    pending: [],
    replaying: false,
    unsubscribe: () => {},
  };
  queue.unsubscribe = queryClient.getQueryCache().subscribe((event) => {
    if (queue.replaying || queue.pending.length === 0) return;
    if (event.type !== "updated" || event.action.type !== "success") return;
    if (!queue.filters.some((filter) => matchQuery(filter, event.query))) return;
    if (event.query.state.data === undefined) return;

    if (queue.mode === "slots") {
      const { queryHash, queryKey } = event.query;
      const data = event.query.state.data;
      if (!event.action.manual) {
        // Fresh server data advances tracked base slots for this query.
        for (const [slotKey, slotState] of queue.baseSlots) {
          if (!slotKey.startsWith(`${queryHash}\0`)) continue;
          if (slotState.match && !slotState.match(data, queryKey)) continue;
          const current = slotState.read(data, queryKey);
          if (current !== missing) slotState.value = current;
        }
      }
      // Manual writes keep existing base slots untouched so outside optimistic values never poison
      // rollback, while newly matched queries record their initial value before re-applying.
      for (const entry of queue.pending) {
        if (entry.ops) captureMissingSlots(queryClient, queue, entry.ops, queryHash);
      }
      queue.replaying = true;
      try {
        notifyManager.batch(() => {
          for (const entry of queue.pending) {
            if (entry.ops) applyOps(queryClient, entry.ops, queryHash);
          }
        });
      } finally {
        queue.replaying = false;
      }
      return;
    }

    if (event.action.manual) return;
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

interface OptimisticMutationBase<TInput, TData> {
  /** Mutations sharing a scope run serially and replay pending patches in click order. */
  scope: string;
  /** Queries canceled on mutate, snapshotted for rollback, and shielded from stale refetches. */
  filters: readonly QueryFilters[];
  mutationFn: (input: TInput) => Promise<TData>;
  /** Writes the server answer into the base state before replaying later pending patches. */
  applyAnswer?: (queryClient: QueryClient, data: TData, input: TInput) => void;
  /** Queries invalidated once the last pending mutation in the scope settles. */
  invalidate?: readonly QueryKey[];
  meta?: { silent?: boolean; background?: boolean };
}

export type OptimisticMutationOptions<TInput, TData = unknown> = OptimisticMutationBase<
  TInput,
  TData
> &
  (
    | {
        /**
         * Returns an idempotent cache patch computed from the passed queryClient, or undefined for
         * non-optimistic calls (such as forms or confirmations) sharing the same hook.
         */
        patch: (input: TInput) => CachePatch | undefined;
        fields?: undefined;
      }
    | {
        /**
         * Records field- or item-level updates without overwriting unrelated fields or items
         * changed outside this scope. Leave draft empty for non-optimistic calls.
         */
        fields: (input: TInput, draft: OptimisticDraft, queryClient: QueryClient) => void;
        patch?: undefined;
      }
  );

function cancelKeepingMark(queryClient: QueryClient, filter: QueryFilters) {
  const marked = queryClient
    .getQueryCache()
    .findAll(filter)
    .filter((query) => query.state.isInvalidated);
  void queryClient.cancelQueries(filter);
  for (const query of marked) {
    if (!query.state.isInvalidated) {
      void queryClient.invalidateQueries({
        queryKey: query.queryKey,
        exact: true,
        refetchType: "none",
      });
    }
  }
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
    mutationFn: (input) => withKeepalive(() => options.mutationFn(input)),
    onMutate: (input) => {
      const mode = options.fields ? "slots" : "snapshot";
      const queue = ensureQueue(queryClient, options.scope, mode, options.filters);

      if (options.fields) {
        const { draft, ops } = createDraft();
        options.fields(input, draft, queryClient);
        const optimistic = ops.length > 0;
        const entry: PendingEntry = { ops: optimistic ? ops : undefined, optimistic };
        if (optimistic) {
          for (const filter of queue.filters) {
            cancelKeepingMark(queryClient, filter);
          }
          captureMissingSlots(queryClient, queue, ops);
        }
        queue.pending.push(entry);
        if (optimistic) {
          queue.replaying = true;
          try {
            notifyManager.batch(() => applyOps(queryClient, ops));
          } finally {
            queue.replaying = false;
          }
        }
        return { queue, entry };
      }

      const apply = options.patch(input);
      const entry: PendingEntry = { apply, optimistic: apply !== undefined };
      if (apply) {
        for (const filter of queue.filters) {
          cancelKeepingMark(queryClient, filter);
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
          if (queue.mode === "slots") {
            restoreBaseSlots(queryClient, queue);
            if (options.applyAnswer) options.applyAnswer(queryClient, data, input);
            else if (entry.ops) applyOps(queryClient, entry.ops);
            refreshBaseSlots(queryClient, queue);
            for (const remaining of queue.pending) {
              if (remaining.ops) applyOps(queryClient, remaining.ops);
            }
            return;
          }
          for (const { queryKey, data: baseData } of queue.base.values()) {
            patchQueryData(queryClient, queryKey, baseData);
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
