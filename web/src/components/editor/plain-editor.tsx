import { Textarea } from "@/components/ui/textarea";
import { t } from "@/i18n";
import type { EditorProps } from "./types";

/** Edits the Markdown itself. Used when the real editor cannot be loaded. */
export default function PlainEditor({
  value,
  onChange,
  onSubmit,
  placeholder,
  compact,
  autoFocus,
}: EditorProps) {
  return (
    <Textarea
      aria-label={placeholder ?? t("editor.label")}
      value={value}
      placeholder={placeholder}
      autoFocus={autoFocus}
      rows={compact ? 3 : 12}
      onChange={(event) => onChange?.(event.target.value)}
      onKeyDown={(event) => {
        if (event.key !== "Enter" || !(event.metaKey || event.ctrlKey) || !onSubmit) return;
        event.preventDefault();
        onSubmit();
      }}
    />
  );
}
