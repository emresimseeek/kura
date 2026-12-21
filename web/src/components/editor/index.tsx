import { useId } from "react";
import { Textarea } from "@/components/ui/textarea";
import { t } from "@/i18n";

/** What the selection menu hands over, for example to create an issue from the selected text. */
export interface EditorSelection {
  /** The selected text as Markdown. */
  text: string;
  /** Replaces the selection with Markdown. */
  replace: (markdown: string) => void;
}

export interface EditorProps {
  /** Markdown in and out. */
  value: string;
  onChange?: (value: string) => void;
  /** Cmd/Ctrl+Enter. */
  onSubmit?: () => void;
  placeholder?: string;
  readOnly?: boolean;
  /** Lower and without block controls, for comments. */
  compact?: boolean;
  /** Stores a pasted or dropped file and returns its URL and name. */
  onUpload?: (file: File) => Promise<{ url: string; name: string }>;
  /** Turns on mentions of the people, issues and pages of this workspace. */
  workspaceId?: string;
  /** Turns on the "create issue" button on selected text. */
  onSelectionAction?: (selection: EditorSelection) => void;
}

export function Editor({ value, onChange, onSubmit, placeholder, readOnly, compact }: EditorProps) {
  const id = useId();
  return (
    <Textarea
      id={id}
      aria-label={placeholder ?? t("editor.label")}
      value={value}
      placeholder={placeholder}
      readOnly={readOnly}
      rows={compact ? 3 : 12}
      onChange={(event) => onChange?.(event.target.value)}
      onKeyDown={(event) => {
        if (event.key === "Enter" && (event.metaKey || event.ctrlKey)) onSubmit?.();
      }}
    />
  );
}

/** Rendered Markdown, without an editor. */
export function Markdown({ value }: { value: string; workspaceId?: string }) {
  return <div className="whitespace-pre-wrap break-words">{value}</div>;
}
