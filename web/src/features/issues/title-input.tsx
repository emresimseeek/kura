import { useRef, useState } from "react";
import type { IssueUpdate } from "@/api/issues";
import { limits } from "@/api/limits";
import type { Issue } from "@/api/types";
import { Input } from "@/components/ui/input";
import { t } from "@/i18n";
import { cn } from "@/lib/utils";
import { focusIssue } from "./selection";

interface TitleInputProps {
  issue: Issue;
  onUpdate: (input: IssueUpdate) => void;
  onDone: () => void;
  className?: string;
}

/** Edits a title in place. Enter and leaving the field save, Esc puts the old title back. */
export function TitleInput({ issue, onUpdate, onDone, className }: TitleInputProps) {
  const [title, setTitle] = useState(issue.title);
  const done = useRef(false);

  const finish = (save: boolean) => {
    if (done.current) return;
    done.current = true;
    const next = title.trim();
    if (save && next && next !== issue.title) {
      onUpdate({ id: issue.id, title: next, revision: issue.revision });
    }
    onDone();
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
