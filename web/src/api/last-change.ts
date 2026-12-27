import { useSyncExternalStore } from "react";

// What the person changed last in this tab, so that it can be taken back. The server says with each
// answer whether that is possible. Every later change forgets the one before, also one that cannot
// be taken back: otherwise the key would silently take back something older.

/** One change of the person, which can need several requests. */
export interface Change {
  /** What the server called its parts, for POST /undo. */
  actions: string[];
  /** Issues that went to the trash. Restoring them is what takes that back. */
  trashed: string[];
  issues: Set<string>;
  /** Issues that are counted, but not known. */
  others: number;
  did: "changed" | "archived" | "finished";
  /** The key of the issue, when it is one. */
  name?: string;
}

export interface Told {
  ids?: string[];
  count?: number;
  did?: Change["did"];
  name?: string;
}

let last: Change | null = null;
const running = new Set<Promise<void>>();
const watchers = new Set<() => void>();
const listeners = new Set<(change: Change) => void>();

function setLast(change: Change | null) {
  last = change;
  for (const watcher of watchers) watcher();
}

export const newChange = (): Change => ({
  actions: [],
  trashed: [],
  issues: new Set(),
  others: 0,
  did: "changed",
});

let present: Change | null = null;

/**
 * The same for all that starts in one event, such as the issues of one drag. The timer runs after
 * everything that follows directly from the event.
 */
export function thisChange(): Change {
  if (!present) {
    present = newChange();
    setTimeout(() => {
      present = null;
    });
  }
  return present;
}

/** Requests that change nothing of the work: the account and inbox, a sign of life, a preview. */
const aside = /^\/(me|auth|undo|short-links)(\/|$)|\/(visit|preview)$/;

/** The client calls this with every request that writes, and then with what became of it. */
export function trackChange(path: string, change = newChange()) {
  if (aside.test(path)) return { saved: () => {}, failed: () => {} };
  let done = () => {};
  const request = new Promise<void>((resolve) => {
    done = resolve;
  });
  running.add(request);
  const end = (next: Change | null) => {
    running.delete(request);
    done();
    setLast(next);
  };
  return {
    saved: (action: string | null) => {
      if (action) change.actions.push(action);
      end(change.actions.length > 0 ? change : null);
    },
    /** A request that the server did not refuse may have been carried out. */
    failed: (refused: boolean) => end(refused ? last : null),
  };
}

/** Says what a change was, for whoever offers to take it back. */
export function tellChange(change: Change, { ids = [], count = 0, did, name }: Told) {
  for (const id of ids) change.issues.add(id);
  change.others += count;
  change.did = did ?? change.did;
  change.name = name;
  if (last === change) for (const listener of listeners) listener(change);
}

export function tellTrashed(ids: string[], name?: string) {
  if (ids.length > 0) setLast({ ...newChange(), trashed: ids, issues: new Set(ids), name });
}

export function onChangeTold(listener: (change: Change) => void): () => void {
  listeners.add(listener);
  return () => {
    listeners.delete(listener);
  };
}

/** Whether there is something to take back, or a change is on its way that may be. */
export const canUndo = () => last !== null || running.size > 0;

function watch(watcher: () => void) {
  watchers.add(watcher);
  return () => {
    watchers.delete(watcher);
  };
}

export const useCanUndo = () => useSyncExternalStore(watch, canUndo);

/**
 * Hands out what is to be taken back, which can happen only once: the given change, or the last one
 * as soon as every change that began before has its answer.
 */
export async function takeChange(given?: Change): Promise<Change | null> {
  while (!given && running.size > 0) await Promise.all(running);
  const change = given ?? last;
  setLast(null);
  return change;
}

/** Keeps what could not be taken back yet, unless something else was changed since. */
export function keepChange(change: Change) {
  if (!last) setLast(change);
}
