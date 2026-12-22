import type { DehydratedState, Query, QueryClient } from "@tanstack/react-query";
import {
  type PersistedClient,
  type Persister,
  persistQueryClientRestore,
  persistQueryClientSubscribe,
} from "@tanstack/react-query-persist-client";
import { keepTime } from "./freshness";
import type { Account, IssueQuery } from "./types";

// The last state of the screens, kept in the browser so that a reload shows it at once. It belongs
// to one person and one version of the app. Without storage everything works, only without this.

type StoredQuery = DehydratedState["queries"][number];

/** Whose data it is and which version of the app wrote it. */
interface Head {
  owner: string;
  build: string;
}

const databaseName = "kura";
const storeName = "cache";
/** Before every other key, which are the hashes of queries. */
const headKey = "";
/** A slow disk must not hold up the first screen, nor a sign-out. */
const patience = 400;
const writeDelay = 1_000;
/** Data that did not change is written again after this time, so that it does not count as old. */
const renewTime = 60 * 60_000;
/** Writing longer lists would hold up the page. */
const longestList = 2_000;
const mostQueries = 400;

/** Lists only what may be stored: no sessions, keys, tokens, invitations, or data of admins. */
const kinds = new Set([
  "instance",
  "workspaces",
  "project",
  "sprint",
  "issues",
  "issue",
  "pages",
  "page",
  "notifications",
]);
const workspaceParts = new Set([
  "activity",
  "filters",
  "home",
  "labels",
  "members",
  "needs-you",
  "people",
  "projects",
  "spaces",
  "standards",
  "templates",
]);

export function isStored({ queryKey, state }: Pick<Query, "queryKey" | "state">): boolean {
  if (state.status !== "success" || state.data === undefined) return false;
  const [kind, , part] = queryKey;
  if (kind === "account") return queryKey.length === 1;
  if (kind === "workspace") return workspaceParts.has(String(part)) && queryKey.length < 5;
  if (kind === "issues") {
    // What someone searched for is not worth keeping.
    if ((part as IssueQuery | undefined)?.q) return false;
    return ((state.data as { items?: unknown[] } | null)?.items?.length ?? 0) <= longestList;
  }
  if (kind === "page" && part === "revisions") return false;
  return kinds.has(String(kind));
}

function answer<T>(request: IDBRequest<T>): Promise<T> {
  return new Promise((resolve, reject) => {
    request.onsuccess = () => resolve(request.result);
    request.onerror = () => reject(request.error);
  });
}

let opened: Promise<IDBDatabase> | undefined;

function open(): Promise<IDBDatabase> {
  opened ??= (async () => {
    const request = indexedDB.open(databaseName, 1);
    request.onupgradeneeded = () => request.result.createObjectStore(storeName);
    const database = await answer(request);
    const drop = () => {
      opened = undefined;
      database.close();
    };
    database.onclose = drop;
    database.onversionchange = drop;
    return database;
  })();
  return opened;
}

/** Runs the steps in one transaction and waits until it is written. */
async function change(steps: (store: IDBObjectStore) => void): Promise<void> {
  const transaction = (await open()).transaction(storeName, "readwrite");
  const done = new Promise<void>((resolve, reject) => {
    transaction.oncomplete = () => resolve();
    transaction.onabort = () => reject(transaction.error);
  });
  steps(transaction.objectStore(storeName));
  await done;
}

async function readAll(): Promise<{ head?: Head; queries: StoredQuery[] }> {
  const store = (await open()).transaction(storeName).objectStore(storeName);
  // The head has the first key.
  const [head, ...queries] = await answer(store.getAll() as IDBRequest<unknown[]>);
  return { head: head as Head | undefined, queries: queries as StoredQuery[] };
}

function inTime<T>(work: Promise<T>): Promise<T | undefined> {
  const late = new Promise<undefined>((resolve) => setTimeout(resolve, patience, undefined));
  return Promise.race([work.catch(() => undefined), late]);
}

/** The version of this page. Set once at the start. */
let build = "";
/** What the store holds as far as this tab knows, by hash. */
const written = new Map<string, { data: unknown; at: number }>();

/** Empties the store and makes it the store of this person and version. */
export async function claimStored(owner: string): Promise<void> {
  written.clear();
  const head: Head = { owner, build };
  await inTime(
    change((store) => {
      store.clear();
      store.put(head, headKey);
    }),
  );
}

/** Nothing can be written after this until someone signs in. */
export async function forgetStored(): Promise<void> {
  written.clear();
  await inTime(change((store) => store.clear()));
}

/** Writes or removes one query, unless the store belongs to someone else or another version. */
function put(owner: string, hash: string, query: StoredQuery | undefined): Promise<void> {
  return change((store) => {
    const request = store.get(headKey) as IDBRequest<Head | undefined>;
    request.onsuccess = () => {
      const head = request.result;
      if (head?.owner !== owner || head.build !== build) return;
      if (query) store.put(query, hash);
      else store.delete(hash);
    };
  });
}

const idle = (work: () => void) =>
  "requestIdleCallback" in window
    ? window.requestIdleCallback(work, { timeout: 2_000 })
    : setTimeout(work, 50);

/** The person the data came for. Taken from the data itself, never from what another tab says. */
function personIn(queries: StoredQuery[]): string | undefined {
  const account = queries.find(({ queryKey }) => queryKey[0] === "account");
  return (account?.state.data as Account | undefined)?.id;
}

function createPersister(owner: string | null): Persister {
  let latest: StoredQuery[] = [];
  let timer: ReturnType<typeof setTimeout> | undefined;
  let writing = false;
  let failures = 0;

  const write = async () => {
    clearTimeout(timer);
    timer = undefined;
    const queries = latest;
    const person = personIn(queries);
    if (writing || !person || failures > 2) return;
    writing = true;
    try {
      const present = new Set<string>();
      for (const query of queries) {
        const { queryHash: hash, state } = query;
        present.add(hash);
        const known = written.get(hash);
        const isSame = known?.data === state.data;
        if (known && isSame && state.dataUpdatedAt - known.at < renewTime) continue;
        await put(person, hash, query);
        written.set(hash, { data: state.data, at: state.dataUpdatedAt });
      }
      for (const hash of written.keys()) {
        if (present.has(hash)) continue;
        await put(person, hash, undefined);
        written.delete(hash);
      }
      failures = 0;
    } catch {
      // Blocked or full. What is there stays as it is.
      failures += 1;
    } finally {
      writing = false;
    }
  };

  document.addEventListener("visibilitychange", () => {
    if (document.visibilityState === "hidden" && timer !== undefined) void write();
  });

  return {
    persistClient: ({ clientState }: PersistedClient) => {
      latest = clientState.queries;
      timer ??= setTimeout(() => idle(() => void write()), writeDelay);
    },
    restoreClient: async () => {
      if (!owner) return undefined;
      const stored = await inTime(readAll());
      if (!stored) return undefined;
      if (stored.head?.owner !== owner) {
        await claimStored(owner);
        return undefined;
      }
      const oldest = Date.now() - keepTime;
      const queries: StoredQuery[] = [];
      const newestFirst = stored.queries.sort(
        (a, b) => b.state.dataUpdatedAt - a.state.dataUpdatedAt,
      );
      for (const query of newestFirst) {
        const { data, dataUpdatedAt } = query.state;
        // Those left out are removed with the first write.
        written.set(query.queryHash, { data, at: dataUpdatedAt });
        if (dataUpdatedAt < oldest || queries.length >= mostQueries) continue;
        // Shown at once, and loaded again as soon as a screen uses it.
        queries.push({ ...query, state: { ...query.state, isInvalidated: true } });
      }
      return {
        timestamp: Date.now(),
        buster: stored.head.build,
        clientState: { queries, mutations: [] },
      };
    },
    removeClient: () => (owner ? claimStored(owner) : forgetStored()),
  };
}

interface Options {
  queryClient: QueryClient;
  /** The person whose data may be shown, or null when nobody is known to be signed in. */
  owner: string | null;
  /** Another value for every version of the app. */
  version: string;
}

/** Fills the cache with what the browser kept, and keeps what comes from now on. */
export async function keepStored({ queryClient, owner, version }: Options) {
  build = version;
  const persister = createPersister(owner);
  try {
    await persistQueryClientRestore({ queryClient, persister, buster: version, maxAge: keepTime });
  } catch {
    // Without it the screens load everything.
  }
  persistQueryClientSubscribe({
    queryClient,
    persister,
    dehydrateOptions: {
      shouldDehydrateQuery: isStored,
      shouldDehydrateMutation: () => false,
    },
  });
}
