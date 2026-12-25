import { ArrowUp, Paperclip } from "lucide-react";
import { type KeyboardEvent, useRef, useState } from "react";
import { useAttachWorkspaceFile } from "@/api/runners";
import { FormError } from "@/components/error-state";
import { Button } from "@/components/ui/button";
import { Spinner } from "@/components/ui/spinner";
import { t } from "@/i18n";
import { cn } from "@/lib/utils";

interface AgentComposerProps {
  workspaceId: string;
  placeholder: string;
  value: string;
  onChange: (value: string) => void;
  onSend: () => unknown;
  pending?: boolean;
  disabled?: boolean;
  error?: unknown;
  /** Compact single-row pill used inside the canvas card and run view. */
  compact?: boolean;
  /** Shows a quiet Stop action next to send while a job is running. */
  onStop?: () => void;
  stopping?: boolean;
  className?: string;
}

/** Message box matching the calm rounded composer across canvas, talk, run and phone views. */
export function AgentComposer({
  workspaceId,
  placeholder,
  value,
  onChange,
  onSend,
  pending = false,
  disabled = false,
  error,
  compact = false,
  onStop,
  stopping = false,
  className,
}: AgentComposerProps) {
  const fileRef = useRef<HTMLInputElement>(null);
  const attach = useAttachWorkspaceFile(workspaceId);
  const [uploading, setUploading] = useState(false);
  const [uploadError, setUploadError] = useState<unknown>(null);

  const canSend = value.trim().length > 0 && !pending && !disabled && !uploading;

  const submit = () => {
    if (!canSend) return;
    void onSend();
  };

  const handleKeyDown = (event: KeyboardEvent<HTMLTextAreaElement>) => {
    if (event.key === "Enter" && (event.metaKey || event.ctrlKey || (!event.shiftKey && compact))) {
      event.preventDefault();
      submit();
    }
  };

  const handleFiles = async (files: FileList | null) => {
    if (!files || files.length === 0) return;
    setUploadError(null);
    setUploading(true);
    try {
      const additions: string[] = [];
      for (const file of Array.from(files)) {
        const uploaded = await attach(file);
        const safeName = uploaded.name.replaceAll("[", "(").replaceAll("]", ")");
        additions.push(
          uploaded.isImage ? `![${safeName}](${uploaded.url})` : `[${safeName}](${uploaded.url})`,
        );
      }
      const next = [value.trimEnd(), ...additions].filter(Boolean).join("\n");
      onChange(next);
    } catch (err) {
      setUploadError(err);
    } finally {
      setUploading(false);
      if (fileRef.current) fileRef.current.value = "";
    }
  };

  const attachButton = (
    <>
      <input
        ref={fileRef}
        type="file"
        multiple
        className="sr-only"
        tabIndex={-1}
        aria-hidden="true"
        onChange={(event) => void handleFiles(event.target.files)}
      />
      <Button
        type="button"
        variant="ghost"
        size="icon-sm"
        disabled={disabled || uploading}
        aria-label={t("agents.composer.attach")}
        className="shrink-0 text-muted-foreground hover:text-foreground pointer-coarse:size-11"
        onClick={() => fileRef.current?.click()}
      >
        {uploading ? <Spinner /> : <Paperclip aria-hidden="true" />}
      </Button>
    </>
  );

  const sendButton = (
    <Button
      type="button"
      size="icon"
      disabled={!canSend}
      aria-label={t("agents.composer.send")}
      className={cn(
        "shrink-0 rounded-lg bg-foreground text-background hover:bg-foreground/90 disabled:opacity-40",
        compact ? "size-8 pointer-coarse:size-9" : "size-8 pointer-coarse:size-9",
      )}
      onClick={submit}
    >
      {pending ? <Spinner /> : <ArrowUp aria-hidden="true" className="size-4" />}
    </Button>
  );

  return (
    <div className={cn("grid gap-1.5", className)}>
      {(Boolean(error) || Boolean(uploadError)) && <FormError error={error ?? uploadError} />}
      {compact ? (
        <div className="flex min-h-[52px] items-center gap-2 rounded-[14px] border border-input bg-background py-1.5 pr-[9px] pl-4 focus-within:ring-2 focus-within:ring-ring">
          <textarea
            rows={1}
            value={value}
            disabled={disabled}
            placeholder={placeholder}
            aria-label={placeholder}
            onChange={(event) => onChange(event.target.value)}
            onKeyDown={handleKeyDown}
            className="max-h-28 min-h-6 min-w-0 flex-1 resize-none bg-transparent text-sm leading-5 outline-none placeholder:text-muted-foreground disabled:opacity-50"
          />
          {attachButton}
          {sendButton}
        </div>
      ) : (
        <div className="flex min-h-[104px] flex-col justify-between rounded-[16px] border border-input bg-background pt-3.5 pr-3 pb-3 pl-4 focus-within:ring-2 focus-within:ring-ring">
          <textarea
            rows={2}
            value={value}
            disabled={disabled}
            placeholder={placeholder}
            aria-label={placeholder}
            onChange={(event) => onChange(event.target.value)}
            onKeyDown={handleKeyDown}
            className="max-h-40 min-h-10 w-full resize-none bg-transparent text-[15px] leading-6 outline-none placeholder:text-muted-foreground disabled:opacity-50"
          />
          <div className="flex items-center gap-2 pt-2">
            {attachButton}
            <span className="flex-1" />
            {onStop && (
              <Button
                type="button"
                variant="ghost"
                size="sm"
                pending={stopping}
                className="text-muted-foreground hover:text-foreground"
                onClick={onStop}
              >
                {t("agents.composer.stop")}
              </Button>
            )}
            {sendButton}
          </div>
        </div>
      )}
    </div>
  );
}
