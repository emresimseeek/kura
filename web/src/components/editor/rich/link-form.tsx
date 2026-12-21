import type { Editor } from "@tiptap/react";
import { Check, Unlink } from "lucide-react";
import { type FormEvent, useEffect, useId, useRef, useState } from "react";
import { IconButton } from "@/components/icon-button";
import { Input } from "@/components/ui/input";
import { t } from "@/i18n";
import { isSafeHref } from "../references";
import { onEscape } from "./context";

/** Completes what people type: "example.com" and "ada@example.com" are addresses too. */
function toHref(text: string): string {
  if (isSafeHref(text) || /^[a-z][a-z\d+.-]*:(?!\d)/i.test(text)) return text;
  return /^[^\s@/]+@[^\s@/]+\.[^\s@/]+$/.test(text) ? `mailto:${text}` : `https://${text}`;
}

interface LinkFormProps {
  editor: Editor;
  /** Puts the form on the page, which it must be on to take the focus. Must not change. */
  show: (editor: Editor) => void;
  onClose: () => void;
}

export function LinkForm({ editor, show, onClose }: LinkFormProps) {
  const [current] = useState<string>(() => editor.getAttributes("link").href ?? "");
  const [text, setText] = useState(current);
  const [invalid, setInvalid] = useState(false);
  const input = useRef<HTMLInputElement>(null);
  const errorId = useId();

  useEffect(() => {
    show(editor);
    input.current?.focus();
    input.current?.select();
  }, [editor, show]);

  useEffect(() =>
    onEscape(() => {
      if (document.activeElement !== input.current) return false;
      onClose();
      editor.commands.focus();
      return true;
    }),
  );

  const remove = () => {
    editor.chain().focus().extendMarkRange("link").unsetLink().run();
    onClose();
  };

  const submit = (event: FormEvent) => {
    event.preventDefault();
    // The editor may be inside a form of its own.
    event.stopPropagation();
    if (!text.trim()) return remove();
    const href = toHref(text.trim());
    if (/\s/.test(href) || !isSafeHref(href)) return setInvalid(true);
    editor.chain().focus().extendMarkRange("link").setLink({ href }).run();
    onClose();
  };

  return (
    <div>
      <div className="flex items-center gap-0.5">
        <Input
          ref={input}
          value={text}
          onChange={(event) => {
            setText(event.target.value);
            setInvalid(false);
          }}
          onKeyDown={(event) => {
            if (event.key === "Enter" && !event.nativeEvent.isComposing) submit(event);
          }}
          inputMode="url"
          autoComplete="off"
          spellCheck={false}
          aria-label={t("editor.linkAddress")}
          aria-invalid={invalid}
          aria-describedby={invalid ? errorId : undefined}
          placeholder={t("editor.linkAddress")}
          className="h-7 w-56"
        />
        <IconButton label={t("common.save")} onClick={submit}>
          <Check aria-hidden="true" />
        </IconButton>
        {current && (
          <IconButton label={t("editor.linkRemove")} onClick={remove}>
            <Unlink aria-hidden="true" />
          </IconButton>
        )}
      </div>
      {invalid && (
        <p id={errorId} role="alert" className="px-1 pt-1 text-destructive text-xs">
          {t("editor.linkInvalid")}
        </p>
      )}
    </div>
  );
}
