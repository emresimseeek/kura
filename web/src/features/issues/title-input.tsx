import { useRef, useState } from "react";
import { useUpdateIssue } from "@/api/issues";
import { limits } from "@/api/limits";
import type { Issue } from "@/api/types";
import { Input } from "@/components/ui/input";
import { type TextChange, useDraft } from "@/hooks/use-draft";
import { t } from "@/i18n";
import { cn } from "@/lib/utils";
import { focusIssue } from "./selection";

interface TitleInputProps {
  issue: Issue;
  onDone: () => void;
  className?: string;
}

/**
 * Edits a title in place. Enter and leaving the field save, Esc puts the old title back. A title
 * that could not be saved is kept, and shown again here and in the open issue.
 */
export function TitleInput({ issue, onDone, className }: TitleInputProps) {
  const { mutateAsync } = useUpdateIssue();
  const [draft, setDraft] = useDraft<TextChange>(`issue.${issue.id}`);
  const [title, setTitle] = useState(draft?.title ?? issue.title);
  const done = useRef(false);

  const finish = (save: boolean) => {
    if (done.current) return;
    done.current = true;
    onDone();
    // The draft can hold an unsaved description too, which is not touched here.
    const text = draft?.text;
    const keep = (revision: number) => setDraft(text === undefined ? null : { text, revision });
    const next = title.trim();
    if (!save || !next || next === issue.title) {
      if (draft?.title !== undefined) keep(draft.revision);
      return;
    }
    const revision = draft?.revision ?? issue.revision;
    setDraft({ title: next, text, revision });
    mutateAsync({ id: issue.id, title: next, revision }).then(
      (saved) => keep(saved.revision),
      () => {}, // Shown as a toast. The title stays in the draft.
    );
  };

  return (
    <Input
      autoFocus
      aria-label={t("issues.field.title")}
      maxLength={limits.title}
      value={title}
      className={cn("relative z-10", className)}
      onChange={(event) => setTitle(event.target.value)}
      onFocus={(event) => event.target.select()}
      onBlur={() => finish(true)}
      onKeyDown={(event) => {
        if (event.nativeEvent.isComposing) return;
        if (event.key !== "Enter" && event.key !== "Escape") return;
        event.preventDefault();
        finish(event.key === "Enter");
        requestAnimationFrame(() => focusIssue(issue.id));
      }}
    />
  );
}
