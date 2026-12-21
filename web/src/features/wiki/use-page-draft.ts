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
  const draft = useTextDraft({
    name: `page.${page.id}`,
    current: { title: page.title, text: page.body, revision: page.revision },
    save: ({ title, text, revision }) => update.mutateAsync({ title, body: text, revision }),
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
    save: () => {
      if (!draft.dirty || tooLarge || titleMissing) return;
      void draft.save().then(setSaved);
    },
    discard: () => {
      draft.discard();
      setGeneration((value) => value + 1);
    },
  };
}

export type PageDraft = ReturnType<typeof usePageDraft>;
