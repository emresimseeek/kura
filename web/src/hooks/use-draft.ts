import { useMutation } from "@tanstack/react-query";
import { useAccount } from "@/api/account";
import { isApiError } from "@/api/client";
import { readDraft, useDraftValue, writeDraft } from "@/lib/drafts";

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
  /** Sends the change with its revision. Put the answer into the cache before returning it. */
  save: (change: TextChange) => Promise<{ revision: number }>;
  /** Loads the current version into the cache. Runs after the answer 409 stale. */
  reload: () => Promise<unknown>;
}

const differs = (draft: TextChange, current: TextVersion) =>
  (draft.title !== undefined && draft.title !== current.title) ||
  (draft.text !== undefined && draft.text !== current.text);

/**
 * Editing a title and a text that others can change too. Unsaved text is kept with the revision it
 * started from, and is saved only by save(). When someone else saved in the meantime, conflict is
 * true and <TextConflict> asks what to do.
 */
export function useTextDraft({ name, current, save, reload }: TextDraftOptions) {
  const key = `${useAccount().id}.${name}`;
  const stored = useDraftValue<TextChange>(key);
  const draft = stored && differs(stored, current) ? stored : null;

  const mutation = useMutation({
    mutationFn: async (sent: TextChange) => {
      let revision: number;
      try {
        ({ revision } = await save(sent));
      } catch (error) {
        if (isApiError(error, "stale")) await reload();
        throw error;
      }
      // What was typed while the request ran is still unsaved, now on top of the new revision.
      const latest = readDraft<TextChange>(key);
      const rest: TextChange = { revision };
      if (latest?.title !== sent.title) rest.title = latest?.title;
      if (latest?.text !== sent.text) rest.text = latest?.text;
      writeDraft(key, rest.title === undefined && rest.text === undefined ? null : rest);
    },
    meta: { silent: true },
  });

  const conflict = draft !== null && !mutation.isPending && draft.revision < current.revision;

  const edit = (change: { title?: string; text?: string }) => {
    const next = { ...(draft ?? { revision: current.revision }), ...change };
    writeDraft(key, differs(next, current) ? next : null);
  };

  /** True once everything is saved. False after an error, which is in error or conflict. */
  const send = async (revision: number, part?: "title"): Promise<boolean> => {
    if (!draft) return true;
    if (mutation.isPending) return false;
    try {
      await mutation.mutateAsync(part ? { title: draft.title, revision } : { ...draft, revision });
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
    setText: (text: string) => edit({ text }),
    save: () => (conflict ? Promise.resolve(false) : send(draft?.revision ?? current.revision)),
    /** Saves the title alone. An edited text stays unsaved. */
    saveTitle: () =>
      conflict || draft?.title === undefined
        ? Promise.resolve(false)
        : send(draft.revision, "title"),
    saving: mutation.isPending,
    error: draft && !conflict ? mutation.error : null,
    /** Someone else saved a newer version, which is in current. */
    conflict,
    /** Saves the edited text on top of the newer version. */
    keepMine: () => send(current.revision),
    /** Drops the unsaved text, after a conflict or on cancel. */
    discard: () => {
      mutation.reset();
      writeDraft(key, null);
    },
  };
}

export type TextDraft = ReturnType<typeof useTextDraft>;
