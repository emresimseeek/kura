import { FileCode2, Maximize2, Upload, X } from "lucide-react";
import { type FormEvent, useCallback, useEffect, useId, useRef, useState } from "react";
import { flushSync } from "react-dom";
import { api, htmlPageUrl } from "@/api/client";
import { byteLength, limits } from "@/api/limits";
import { useFindUser } from "@/api/members";
import type { Page, StoredFile } from "@/api/types";
import { useUpdatePage } from "@/api/wiki";
import { FormError } from "@/components/error-state";
import { RelativeTime } from "@/components/relative-time";
import { TextField } from "@/components/text-field";
import { Button } from "@/components/ui/button";
import {
  Dialog,
  DialogBody,
  DialogContent,
  DialogDescription,
  DialogFooter,
  DialogHeader,
  DialogTitle,
} from "@/components/ui/dialog";
import { Label } from "@/components/ui/label";
import { Textarea } from "@/components/ui/textarea";
import { ToggleGroup, ToggleGroupItem } from "@/components/ui/toggle-group";
import { t } from "@/i18n";
import { creditName } from "@/lib/credit";
import { formatBytes } from "@/lib/format";
import { useDark } from "@/lib/theme";
import { HtmlPageLinks } from "./html-links";
import { htmlToText } from "./html-text";
import { useWiki } from "./space";

export type HtmlSourceMode = "file" | "paste";

export interface HtmlDraftValue {
  mode: HtmlSourceMode;
  file: File | null;
  text: string;
  tooLarge: boolean;
}

export function HtmlInput({
  value,
  onChange,
  onFilePicked,
}: {
  value: HtmlDraftValue;
  onChange: (next: HtmlDraftValue) => void;
  onFilePicked?: (file: File) => void;
}) {
  const inputRef = useRef<HTMLInputElement>(null);
  const labelId = useId();
  const pasteId = useId();

  const pickFile = (file: File | null) => {
    if (!file) return;
    const next: HtmlDraftValue = {
      ...value,
      mode: "file",
      file,
      tooLarge: file.size > limits.htmlBytes,
    };
    onChange(next);
    if (!next.tooLarge) onFilePicked?.(file);
  };

  return (
    <div className="grid gap-3">
      <div className="grid gap-2">
        <Label id={labelId}>{t("wiki.html.source")}</Label>
        <ToggleGroup
          type="single"
          variant="outline"
          size="sm"
          spacing={0}
          value={value.mode}
          aria-labelledby={labelId}
          onValueChange={(next) => {
            if (!next) return;
            const mode = next as HtmlSourceMode;
            onChange({
              ...value,
              mode,
              tooLarge:
                mode === "file"
                  ? (value.file?.size ?? 0) > limits.htmlBytes
                  : byteLength(value.text) > limits.htmlBytes,
            });
          }}
        >
          <ToggleGroupItem value="file">{t("wiki.html.upload")}</ToggleGroupItem>
          <ToggleGroupItem value="paste">{t("wiki.html.paste")}</ToggleGroupItem>
        </ToggleGroup>
      </div>

      {value.mode === "file" ? (
        <div className="grid gap-2">
          <input
            ref={inputRef}
            type="file"
            accept=".html,.htm,text/html"
            className="hidden"
            aria-label={t("wiki.html.chooseFile")}
            onChange={(event) => {
              const file = event.target.files?.[0] ?? null;
              event.target.value = "";
              pickFile(file);
            }}
          />
          <div className="flex flex-wrap items-center gap-2">
            <Button type="button" variant="outline" onClick={() => inputRef.current?.click()}>
              <Upload aria-hidden="true" />
              {t(value.file ? "wiki.html.changeFile" : "wiki.html.chooseFile")}
            </Button>
            {value.file && (
              <span className="min-w-0 truncate text-muted-foreground text-xs tabular-nums">
                {value.file.name} ({formatBytes(value.file.size)})
              </span>
            )}
          </div>
          <p className="text-muted-foreground text-xs">{t("wiki.html.fileHint")}</p>
        </div>
      ) : (
        <div className="grid gap-2">
          <Label htmlFor={pasteId}>{t("wiki.html.pasteLabel")}</Label>
          <Textarea
            id={pasteId}
            rows={8}
            className="font-mono text-xs"
            placeholder="<!doctype html>"
            value={value.text}
            onChange={(event) => {
              const text = event.target.value;
              onChange({
                ...value,
                text,
                tooLarge: byteLength(text) > limits.htmlBytes,
              });
            }}
          />
        </div>
      )}

      {value.tooLarge && (
        <p role="alert" className="text-destructive text-xs">
          {t("wiki.html.tooLarge")}
        </p>
      )}
    </div>
  );
}

/** Uploads an HTML file to the workspace staging endpoint and returns its ID. */
export async function uploadHtmlFile(workspaceId: string, file: File): Promise<string> {
  const uploaded = await api.upload<StoredFile>(`/workspaces/${workspaceId}/files`, file);
  return uploaded.id;
}

interface HtmlPageFrameProps {
  page: Page;
  onReplace?: () => void;
}

/**
 * Shows an uploaded HTML page inside a sandboxed iframe and a quiet header bar that identifies it
 * as user-supplied content. The frame takes over whether Kura is light or dark, so a page that
 * knows both follows; the browser puts one that knows only light on white. Printing outputs extracted text only.
 */
export function HtmlPageFrame({ page, onReplace }: HtmlPageFrameProps) {
  const wiki = useWiki();
  const editor = useFindUser(wiki.workspaceId)(page.updated_by);
  const dark = useDark();
  const [fullSize, setFullSize] = useState(false);
  const fullUrl = htmlPageUrl(page.id, page.revision);
  const attribution = (
    <div className="flex min-w-0 items-center gap-2">
      <FileCode2 aria-hidden="true" className="size-4 shrink-0" />
      <span className="min-w-0 break-words">
        {t("wiki.html.notice", { name: creditName(editor, page.imported_name) })}{" "}
        <RelativeTime value={page.updated_at} />
      </span>
    </div>
  );
  const inline = useRef<HTMLIFrameElement>(null);
  const full = useRef<HTMLIFrameElement>(null);
  const frames = useCallback(() => [inline.current, full.current], []);
  const closeFull = useCallback(() => setFullSize(false), []);
  const iframe = (ref: typeof inline, className: string) => (
    <iframe
      ref={ref}
      // Safari tells a page only when it loads whether it stands on a dark ground.
      key={`${page.id}:${page.revision}:${dark}`}
      src={fullUrl}
      title={page.title}
      sandbox="allow-scripts"
      referrerPolicy="no-referrer"
      className={className}
    />
  );

  return (
    <>
      <div className="overflow-hidden rounded-lg border border-border bg-card print:hidden">
        <div className="flex flex-wrap items-center justify-between gap-2 border-border border-b bg-muted/60 px-3 py-2 text-muted-foreground text-xs">
          {attribution}
          <div className="flex shrink-0 flex-wrap items-center gap-1">
            {onReplace && (
              <Button type="button" variant="ghost" size="sm" onClick={onReplace}>
                {t("wiki.html.replace")}
              </Button>
            )}
            {page.body && (
              <Button type="button" variant="ghost" size="sm" onClick={() => setFullSize(true)}>
                {t("wiki.html.openFull")}
                <Maximize2 aria-hidden="true" />
              </Button>
            )}
          </div>
        </div>
        {page.body ? (
          iframe(inline, "block h-[75vh] min-h-[360px] w-full border-0")
        ) : (
          <div className="flex min-h-48 flex-col items-center justify-center gap-3 p-6 text-center text-muted-foreground text-sm">
            <p>{t("wiki.html.empty")}</p>
            {onReplace && (
              <Button type="button" variant="outline" size="sm" onClick={onReplace}>
                {t("wiki.html.replace")}
              </Button>
            )}
          </div>
        )}
      </div>
      <Dialog open={fullSize} onOpenChange={setFullSize}>
        <DialogContent
          showCloseButton={false}
          className="flex h-[calc(100vh-2rem)] max-h-none w-[calc(100vw-2rem)] max-w-none flex-col gap-0 overflow-hidden p-0 sm:max-w-none"
        >
          <DialogHeader className="sr-only">
            <DialogTitle>{page.title}</DialogTitle>
            <DialogDescription>
              {t("wiki.html.notice", { name: creditName(editor, page.imported_name) })}
            </DialogDescription>
          </DialogHeader>
          <div className="flex shrink-0 flex-wrap items-center justify-between gap-2 border-border border-b bg-muted/60 px-3 py-2 text-muted-foreground text-xs">
            {attribution}
            <div className="flex shrink-0 flex-wrap items-center gap-1">
              {onReplace && (
                <Button
                  type="button"
                  variant="ghost"
                  size="sm"
                  onClick={() => {
                    setFullSize(false);
                    onReplace();
                  }}
                >
                  {t("wiki.html.replace")}
                </Button>
              )}
              <Button
                type="button"
                variant="ghost"
                size="sm"
                onClick={() => setFullSize(false)}
                aria-label={t("common.close")}
              >
                <X aria-hidden="true" />
                {t("common.close")}
              </Button>
            </div>
          </div>
          <div className="min-h-0 flex-1">
            {fullSize && iframe(full, "block h-full w-full border-0")}
          </div>
        </DialogContent>
      </Dialog>
      <HtmlPageLinks frames={frames} onLeave={closeFull} />
      <PrintedText html={page.body} />
    </>
  );
}

/** The text of a page on paper. Reading it out of a large page takes long, so only a print does it. */
function PrintedText({ html }: { html: string }) {
  const [text, setText] = useState("");
  useEffect(() => {
    // The browser takes its picture right after this event.
    const fill = () => flushSync(() => setText(htmlToText(html)));
    const clear = () => setText("");
    window.addEventListener("beforeprint", fill);
    window.addEventListener("afterprint", clear);
    return () => {
      window.removeEventListener("beforeprint", fill);
      window.removeEventListener("afterprint", clear);
    };
  }, [html]);
  return <div className="hidden whitespace-pre-wrap break-words text-sm print:block">{text}</div>;
}

interface ReplaceHtmlDialogProps {
  page: Page;
  open: boolean;
  onOpenChange: (open: boolean) => void;
}

export function ReplaceHtmlDialog({ page, open, onOpenChange }: ReplaceHtmlDialogProps) {
  return (
    <Dialog open={open} onOpenChange={onOpenChange}>
      <DialogContent className="sm:max-w-xl">
        <DialogHeader>
          <DialogTitle>{t("wiki.html.replaceTitle")}</DialogTitle>
          <DialogDescription>{t("wiki.html.replaceDescription")}</DialogDescription>
        </DialogHeader>
        {open && <ReplaceHtmlForm page={page} onClose={() => onOpenChange(false)} />}
      </DialogContent>
    </Dialog>
  );
}

function ReplaceHtmlForm({ page, onClose }: { page: Page; onClose: () => void }) {
  const wiki = useWiki();
  const update = useUpdatePage(page.id, { silent: true });
  const [source, setSource] = useState<HtmlDraftValue>({
    mode: "file",
    file: null,
    text: "",
    tooLarge: false,
  });
  const [note, setNote] = useState("");
  const [uploading, setUploading] = useState(false);
  const [error, setError] = useState<unknown>(null);

  const ready =
    !source.tooLarge && (source.mode === "file" ? source.file !== null : source.text.length > 0);

  const submit = async (event: FormEvent) => {
    event.preventDefault();
    if (!ready) return;
    setError(null);
    try {
      let fileId: string | undefined;
      if (source.mode === "file" && source.file) {
        setUploading(true);
        fileId = await uploadHtmlFile(wiki.workspaceId, source.file);
      }
      await update.mutateAsync({
        ...(fileId ? { file_id: fileId } : { body: source.text }),
        revision: page.revision,
        note: note.trim() || undefined,
      });
      onClose();
    } catch (err) {
      setError(err);
    } finally {
      setUploading(false);
    }
  };

  return (
    <form onSubmit={(event) => void submit(event)} className="contents">
      <DialogBody>
        <HtmlInput value={source} onChange={setSource} />
        <TextField
          label={t("wiki.save.note")}
          value={note}
          maxLength={300}
          onChange={(event) => setNote(event.target.value)}
        />
      </DialogBody>
      <FormError error={error} />
      <DialogFooter>
        <Button type="button" variant="outline" onClick={onClose}>
          {t("common.cancel")}
        </Button>
        <Button type="submit" pending={uploading || update.isPending} disabled={!ready}>
          {t("wiki.html.replaceSubmit")}
        </Button>
      </DialogFooter>
    </form>
  );
}
