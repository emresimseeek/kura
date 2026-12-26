import { type FormEvent, useId, useState } from "react";
import { limits } from "@/api/limits";
import type { PageKind } from "@/api/types";
import { useCreatePage, useTemplates } from "@/api/wiki";
import { FormError } from "@/components/error-state";
import { TextField } from "@/components/text-field";
import { Button } from "@/components/ui/button";
import { Checkbox } from "@/components/ui/checkbox";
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
import {
  Select,
  SelectContent,
  SelectItem,
  SelectTrigger,
  SelectValue,
} from "@/components/ui/select";
import { ToggleGroup, ToggleGroupItem } from "@/components/ui/toggle-group";
import { missingSections } from "@/features/standards";
import { t } from "@/i18n";
import { persisted } from "@/lib/persisted";
import { type HtmlDraftValue, HtmlInput, uploadHtmlFile } from "./html-page";
import { useOpenPage, useWiki } from "./space";

const blank = "blank";

/** The template that was chosen last, or "blank". Before that a new page starts from the first one. */
const lastTemplate = persisted("wiki.template", "");

interface NewPageDialogProps {
  /** null is closed, "" creates at the top level, otherwise below that page. */
  parentId: string | null;
  onClose: () => void;
}

export function NewPageDialog({ parentId, onClose }: NewPageDialogProps) {
  return (
    <Dialog open={parentId !== null} onOpenChange={(open) => !open && onClose()}>
      <DialogContent>
        <DialogHeader>
          <DialogTitle>{t("wiki.page.new")}</DialogTitle>
          <DialogDescription>
            {t(parentId ? "wiki.page.newBelow" : "wiki.page.newTop")}
          </DialogDescription>
        </DialogHeader>
        {parentId !== null && <NewPageForm parentId={parentId} onClose={onClose} />}
      </DialogContent>
    </Dialog>
  );
}

function NewPageForm({ parentId, onClose }: { parentId: string; onClose: () => void }) {
  const wiki = useWiki();
  const templates = useTemplates(wiki.workspaceId);
  const create = useCreatePage(wiki.spaceId);
  const openPage = useOpenPage();
  const [title, setTitle] = useState("");
  const [kind, setKind] = useState<PageKind>("markdown");
  const [html, setHtml] = useState<HtmlDraftValue>({
    mode: "file",
    file: null,
    text: "",
    tooLarge: false,
  });
  const [uploading, setUploading] = useState(false);
  const [uploadError, setUploadError] = useState<unknown>(null);
  const [chosen, setChosen] = useState(lastTemplate.get());
  const [draft, setDraft] = useState(false);
  const kindLabelId = useId();
  const templateFieldId = useId();
  const draftId = useId();
  const isHtml = kind === "html";
  const available = templates.data?.filter(
    (item) => item.project_id === null || item.project_id === wiki.projectId,
  );
  const template =
    isHtml || chosen === blank
      ? undefined
      : (available?.find((item) => item.id === chosen) ?? available?.[0]);
  const startsAsDraft =
    !isHtml &&
    wiki.standardsOn &&
    template !== undefined &&
    missingSections(template.body, template.sections).length > 0;
  const htmlReady =
    !isHtml || (!html.tooLarge && (html.mode === "file" ? html.file !== null : true));

  const submit = async (event: FormEvent) => {
    event.preventDefault();
    if (!title.trim() || !htmlReady) return;
    setUploadError(null);
    if (!isHtml) {
      lastTemplate.set(chosen);
      create.mutate(
        {
          title: title.trim(),
          parent_id: parentId || undefined,
          kind: "markdown",
          template_id: template?.id,
          icon: template?.icon,
          // An incomplete page starts as a draft anyway.
          state: draft ? "draft" : undefined,
        },
        {
          onSuccess: (page) => {
            onClose();
            openPage(page.id);
          },
        },
      );
      return;
    }
    try {
      let fileId: string | undefined;
      if (html.mode === "file" && html.file) {
        setUploading(true);
        fileId = await uploadHtmlFile(wiki.workspaceId, html.file);
      }
      const page = await create.mutateAsync({
        title: title.trim(),
        parent_id: parentId || undefined,
        kind: "html",
        ...(fileId ? { file_id: fileId } : { body: html.text }),
        state: draft ? "draft" : undefined,
      });
      onClose();
      openPage(page.id);
    } catch (err) {
      setUploadError(err);
    } finally {
      setUploading(false);
    }
  };

  return (
    <form onSubmit={(event) => void submit(event)} className="contents">
      <DialogBody>
        <TextField
          label={t("wiki.page.title")}
          value={title}
          maxLength={limits.title}
          autoFocus
          required
          onChange={(event) => setTitle(event.target.value)}
        />
        <div className="grid gap-2">
          <Label id={kindLabelId}>{t("wiki.html.kind")}</Label>
          <ToggleGroup
            type="single"
            variant="outline"
            size="sm"
            spacing={0}
            value={kind}
            aria-labelledby={kindLabelId}
            onValueChange={(next) => next && setKind(next as PageKind)}
          >
            <ToggleGroupItem value="markdown">{t("wiki.html.markdown")}</ToggleGroupItem>
            <ToggleGroupItem value="html">{t("wiki.html.html")}</ToggleGroupItem>
          </ToggleGroup>
        </div>
        {isHtml ? (
          <HtmlInput
            value={html}
            onChange={setHtml}
            onFilePicked={(file) => {
              if (title.trim()) return;
              const base = file.name.replace(/\.html?$/i, "").trim();
              if (base) setTitle(base.slice(0, limits.title));
            }}
          />
        ) : (
          <div className="grid gap-2">
            <Label htmlFor={templateFieldId}>{t("wiki.page.template")}</Label>
            <Select value={template?.id ?? blank} onValueChange={setChosen}>
              <SelectTrigger id={templateFieldId} className="w-full">
                <SelectValue />
              </SelectTrigger>
              <SelectContent>
                <SelectItem value={blank}>{t("wiki.page.blank")}</SelectItem>
                {available?.map((item) => (
                  <SelectItem key={item.id} value={item.id}>
                    {item.name}
                  </SelectItem>
                ))}
              </SelectContent>
            </Select>
            <FormError error={templates.error} />
          </div>
        )}
        {startsAsDraft ? (
          <p className="text-muted-foreground">{t("standards.new.pageDraft")}</p>
        ) : (
          <div className="flex items-center gap-2">
            <Checkbox
              id={draftId}
              checked={draft}
              onCheckedChange={(on) => setDraft(on === true)}
            />
            <Label htmlFor={draftId}>{t("wiki.page.asDraft")}</Label>
          </div>
        )}
      </DialogBody>
      <FormError error={uploadError ?? create.error} />
      <DialogFooter>
        <Button type="button" variant="outline" onClick={onClose}>
          {t("common.cancel")}
        </Button>
        <Button
          type="submit"
          pending={uploading || create.isPending}
          disabled={!title.trim() || (!isHtml && templates.isPending) || !htmlReady}
        >
          {t("wiki.page.create")}
        </Button>
      </DialogFooter>
    </form>
  );
}
