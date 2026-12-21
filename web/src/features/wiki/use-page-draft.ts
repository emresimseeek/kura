import { useQueryClient } from "@tanstack/react-query";
import { useState } from "react";
import { keys } from "@/api/keys";
import { byteLength, limits } from "@/api/limits";
import type { Page } from "@/api/types";
import { useUpdatePage } from "@/api/wiki";
import { useTextDraft } from "@/hooks/use-draft";

/** The title and text of a page as they are being edited. They are saved only on request. */
export function usePageDraft(page: Page) {
  const queryClient = useQueryClient();
  const update = useUpdatePage(page.id, { silent: true });
  /** Says in the history what this version changed. */
  const [note, setNote] = useState("");
  const draft = useTextDraft({
    name: `page.${page.id}`,
    current: { title: page.title, text: page.body, revision: page.revision },
    save: ({ title, text, revision }) =>
      update.mutateAsync({ title, body: text, revision, note: note.trim() || undefined }),
    reload: () => queryClient.invalidateQueries({ queryKey: keys.page(page.id) }),
  });
  /** Changes when the text is thrown away, so that the editor starts again. */
  const [generation, setGeneration] = useState(0);
  const [saved, setSaved] = useState(false);
  const tooLarge = byteLength(draft.text) > limits.textBytes;
  const titleMissing = draft.title.trim() === "";

  return {
    ...draft,
    editorKey: generation,
    saved: saved && !draft.dirty,
    tooLarge,
    titleMissing,
    note,
    setNote,
    /** True when nothing is left to save. */
    save: async (): Promise<boolean> => {
      if (!draft.dirty) return true;
      if (tooLarge || titleMissing) return false;
      const done = await draft.save();
      setSaved(done);
      if (done) setNote("");
      return done;
    },
    discard: () => {
      draft.discard();
      setGeneration((value) => value + 1);
    },
  };
}

export type PageDraft = ReturnType<typeof usePageDraft>;
