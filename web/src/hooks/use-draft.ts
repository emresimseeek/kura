import { onlineManager, useMutation } from "@tanstack/react-query";
import { useRef, useState } from "react";
import { flushSync } from "react-dom";
import { useAccount } from "@/api/account";
import { isApiError } from "@/api/client";
import { readDraft, useDraftValue, writeDraft } from "@/lib/drafts";
import { onlyBoxesDiffer, saveTicks } from "@/lib/ticks";

/**
 * Unsaved input that survives closing the page, for example useDraft<string>(`comment.${issue.id}`).
 * Set null once it is dropped. Once it is saved, call the third function with what was sent: text
 * that was typed while the request ran stays.
 */
export function useDraft<T>(
  name: string,
): [value: T | null, set: (value: T | null) => void, sent: (value: T) => void] {
  const key = `${useAccount().id}.${name}`;
  const set = (value: T | null) => writeDraft(key, value);
  const sent = (value: T) => {
    if (readDraft<T>(key) === value) set(null);
  };
  return [useDraftValue<T>(key), set, sent];
}

/** The title and text of an issue or page, as the server has them. */
export interface TextVersion {
  title: string;
  text: string;
  revision: number;
}

/** Holds only what was edited, and the revision the edit started from. */
export interface TextChange {
  title?: string;
  text?: string;
  revision: number;
}

interface TextDraftOptions {
  /** "issue." or "page." and the ID. Not the key, which can change. */
  name: string;
  /** What the cache holds now. It may change at any time, edited text stays. */
  current: TextVersion;
  /** Sends the change with its revision. Put the answer into the cache before returning it. Should be a foreground mutation so the top bar follows it and rests for a completion dialog. */
  save: (change: TextChange) => Promise<{ revision: number }>;
  /** Loads the current version into the cache. Runs after the answer 409 stale. */
  reload: () => Promise<unknown>;
  /** Saves a ticked box by itself while nothing else is unsaved. Without it a tick waits like words. */
  ticks?: {
    /** Like save, for a change that nobody asked to save. */
    save: (change: { text: string; revision: number }) => Promise<{ revision: number }>;
    /** Loads the current version into the cache and returns it. */
    load: () => Promise<TextVersion>;
    onSaved?: () => void;
    /** Somebody else changed the line of a box, so that it has to be ticked again. */
    onLost: () => void;
  };
}

const differs = (draft: TextChange, current: TextVersion) =>
  (draft.title !== undefined && draft.title !== current.title) ||
  (draft.text !== undefined && draft.text !== current.text);

/**
 * Editing a title and a text that others can change too. Unsaved text is kept with the revision it
 * started from, and is saved only by save(). When someone else saved in the meantime, conflict is
 * true and <TextConflict> asks what to do.
 */
export function useTextDraft({ name, current, save, reload, ticks }: TextDraftOptions) {
  const key = `${useAccount().id}.${name}`;
  const stored = useDraftValue<TextChange>(key);
  const draft = stored && differs(stored, current) ? stored : null;

  /** While ticks are being saved: when that ends, and the text they are compared with. */
  const ticking = useRef<{ done: Promise<void>; base: string } | null>(null);
  const [quiet, setQuiet] = useState(false);
  const [tickError, setTickError] = useState<unknown>(null);
  /** Goes up when the editor has to start again with the text it is given. */
  const [restarts, setRestarts] = useState(0);

  const startTicks = (base: { text: string; revision: number }) => {
    if (!ticks) return;
    const run = { done: Promise.resolve(), base: base.text };
    let gone = false;
    ticking.current = run;
    setQuiet(true);
    setTickError(null);
    const read = () => readDraft<TextChange>(key);
    run.done = saveTicks(base, {
      read,
      write: (change) => writeDraft(key, change),
      save: ticks.save,
      isStale: (error) => isApiError(error, "stale"),
      load: ticks.load,
      onBase: ({ text }) => {
        run.base = text;
      },
      move: (change, lost) => {
        gone = change === null;
        // Together, or the old editor would take the new text for somebody else's typing.
        flushSync(() => {
          setRestarts((count) => count + 1);
          writeDraft(key, change);
        });
        if (lost) ticks.onLost();
      },
    })
      .then(() => {
        if (read() === null && !gone) ticks.onSaved?.();
      })
      .catch((error: unknown) => {
        setTickError(error);
        const left = read();
        if (left?.title === undefined && left?.text === run.base) writeDraft(key, null);
      })
      .finally(() => {
        ticking.current = null;
        setQuiet(false);
      });
  };

  const reloadMutation = useMutation({
    mutationFn: reload,
    meta: { silent: true },
  });

  const mutation = useMutation({
    mutationFn: async ({ sent, before }: { sent: TextChange; before: string }) => {
      let revision: number;
      try {
        ({ revision } = await save(sent));
      } catch (error) {
        if (isApiError(error, "stale")) await reloadMutation.mutateAsync();
        // Taken back while the request ran, so nothing is unsaved after all.
        const left = readDraft<TextChange>(key);
        if (left?.title === undefined && left?.text === before) writeDraft(key, null);
        throw error;
      }
      // What was typed while the request ran is still unsaved, now on top of the new revision.
      const latest = readDraft<TextChange>(key);
      const rest: TextChange = { revision };
      if (latest?.title !== sent.title) rest.title = latest?.title;
      if (latest?.text !== sent.text) rest.text = latest?.text;
      writeDraft(key, rest.title === undefined && rest.text === undefined ? null : rest);
      const text = sent.text ?? before;
      if (rest.title === undefined && rest.text && onlyBoxesDiffer(text, rest.text)) {
        startTicks({ text, revision });
      }
    },
    // save() is already a foreground mutation whose completion dialog pauses the top bar.
    meta: { silent: true, background: true },
  });

  const conflict =
    draft !== null && !mutation.isPending && !quiet && draft.revision < current.revision;

  const edit = (change: { title?: string; text?: string }) => {
    const next = { ...(draft ?? { revision: current.revision }), ...change };
    // What is taken back while a request runs is a change to what the request saves.
    const busy = mutation.isPending || ticking.current !== null;
    writeDraft(key, busy || differs(next, current) ? next : null);
  };

  /** A box that was ticked is saved at once, unless something else is unsaved as well. */
  const setText = (text: string) => {
    const before = draft?.text ?? current.text;
    edit({ text });
    const run = ticking.current;
    if (run) {
      if (text !== run.base && !onlyBoxesDiffer(run.base, text)) setQuiet(false);
      return;
    }
    // Without a connection it stays in the browser, and the screen says that it is not saved.
    if (mutation.isPending || conflict || !onlineManager.isOnline()) return;
    if (draft?.title !== undefined && draft.title !== current.title) return;
    if (onlyBoxesDiffer(before, text) && onlyBoxesDiffer(current.text, text)) {
      startTicks({ text: current.text, revision: current.revision });
    }
  };

  /** True once everything is saved. False after an error, which is in error or conflict. */
  const send = async (revision: number, part?: "title"): Promise<boolean> => {
    if (!draft) return true;
    if (mutation.isPending) return false;
    let change = draft;
    if (ticking.current) {
      await ticking.current.done;
      const left = readDraft<TextChange>(key);
      if (!left) return true;
      change = left;
      revision = left.revision;
    }
    try {
      const sent = part ? { title: change.title, revision } : { ...change, revision };
      await mutation.mutateAsync({ sent, before: current.text });
      return readDraft(key) === null;
    } catch {
      return false;
    }
  };

  return {
    title: draft?.title ?? current.title,
    text: draft?.text ?? current.text,
    /** There is unsaved text. */
    dirty: draft !== null,
    /** The part that was edited, for copying it. */
    mine: [draft?.title, draft?.text].filter((part) => part !== undefined).join("\n\n"),
    setTitle: (title: string) => edit({ title }),
    setText,
    /** Ticks are being saved, and there is nothing else that is unsaved. */
    quiet,
    restarts,
    save: () => (conflict ? Promise.resolve(false) : send(draft?.revision ?? current.revision)),
    /** Saves the title alone. An edited text stays unsaved. */
    saveTitle: () =>
      conflict || draft?.title === undefined
        ? Promise.resolve(false)
        : send(draft.revision, "title"),
    saving: mutation.isPending,
    error: draft && !conflict ? (mutation.error ?? tickError) : null,
    /** Someone else saved a newer version, which is in current. */
    conflict,
    /** Saves the edited text on top of the newer version. */
    keepMine: () => send(current.revision),
    /** Drops the unsaved text, after a conflict or on cancel. */
    discard: () => {
      mutation.reset();
      setTickError(null);
      writeDraft(key, null);
    },
  };
}

export type TextDraft = ReturnType<typeof useTextDraft>;
