import { Link } from "@tanstack/react-router";
import { Check, CircleDot, Paperclip, Tag, Trash2, X } from "lucide-react";
import { useRef, useState } from "react";
import { fileUrl } from "@/api/client";
import { useLabels } from "@/api/labels";
import { useProjectDetail } from "@/api/projects";
import type { Page, PageIssueOrigin, StoredFile } from "@/api/types";
import { useIssueMatches, usePageFiles, usePageIssueLink, useUpdatePage } from "@/api/wiki";
import { ConfirmDialog } from "@/components/confirm-dialog";
import type { EditorPictures } from "@/components/editor";
import { FormError } from "@/components/error-state";
import { IconButton } from "@/components/icon-button";
import { StatusIcon } from "@/components/issue-icons";
import { ColorDot, LabelBadge } from "@/components/label-badge";
import { innerRowClass, Section } from "@/components/layout";
import { Button } from "@/components/ui/button";
import {
  Command,
  CommandEmpty,
  CommandInput,
  CommandItem,
  CommandList,
} from "@/components/ui/command";
import { Popover, PopoverContent, PopoverTrigger } from "@/components/ui/popover";
import { openIssue } from "@/features/issues";
import { useActiveItem } from "@/hooks/use-active-item";
import { useDebounced } from "@/hooks/use-debounced";
import { t } from "@/i18n";
import { filesOutsideText, pictureTypes } from "@/lib/files";
import { formatBytes } from "@/lib/format";
import { commandFilter } from "@/lib/text";
import { cn } from "@/lib/utils";
import { PageIcon } from "./page-icon";
import { useCanEdit, useWiki } from "./space";

/** The labels of the page. More of them come from the line below the text. */
export function PageLabels({ page }: { page: Page }) {
  const wiki = useWiki();
  const editable = useCanEdit(page);
  const labels = useLabels(wiki.workspaceId);
  const update = useUpdatePage(page.id);
  const [removingId, setRemovingId] = useState<string | null>(null);
  const chosen = labels.data?.filter((label) => page.label_ids.includes(label.id)) ?? [];
  if (chosen.length === 0) return null;
  return (
    <div className="flex flex-wrap items-center gap-1">
      {chosen.map((label) => (
        <LabelBadge
          key={label.id}
          label={label}
          removePending={update.isPending && removingId === label.id}
          removeDisabled={update.isPending && removingId !== label.id}
          onRemove={
            editable
              ? () => {
                  setRemovingId(label.id);
                  update.mutate(
                    { label_ids: page.label_ids.filter((item) => item !== label.id) },
                    { onSettled: () => setRemovingId(null) },
                  );
                }
              : undefined
          }
        />
      ))}
    </div>
  );
}

function useLabelToggle(page: Page) {
  const update = useUpdatePage(page.id);
  return (id: string) =>
    update.mutate({
      label_ids: page.label_ids.includes(id)
        ? page.label_ids.filter((item) => item !== id)
        : [...page.label_ids, id],
    });
}

/** What can be added to a page. Each thing then shows in its own place. */
export function AddLine({
  page,
  pictures = null,
}: {
  page: Page;
  /** Puts pictures into the text while the editor is on screen. */
  pictures?: EditorPictures | null;
}) {
  return (
    <div className="flex flex-wrap items-center gap-1 text-muted-foreground print:hidden">
      <span>{t("wiki.page.add")}</span>
      <AddLabel page={page} />
      <LinkIssue page={page} />
      <AddFile page={page} pictures={pictures} />
    </div>
  );
}

function AddLabel({ page }: { page: Page }) {
  const wiki = useWiki();
  const labels = useLabels(wiki.workspaceId);
  const toggle = useLabelToggle(page);
  return (
    <Popover>
      <PopoverTrigger asChild>
        <Button variant="ghost" size="sm" aria-label={t("wiki.labels.add")}>
          <Tag aria-hidden="true" />
          {t("wiki.page.addLabel")}
        </Button>
      </PopoverTrigger>
      <PopoverContent align="start" className="w-60 p-0">
        <Command filter={commandFilter}>
          <CommandInput placeholder={t("wiki.labels.search")} />
          <CommandList>
            <CommandEmpty>{t("common.noResults")}</CommandEmpty>
            {labels.data?.map((label) => (
              <CommandItem key={label.id} value={label.name} onSelect={() => toggle(label.id)}>
                <ColorDot color={label.color} />
                <span className="min-w-0 flex-1 truncate">{label.name}</span>
                {page.label_ids.includes(label.id) && (
                  <Check aria-label={t("wiki.labels.chosen")} />
                )}
              </CommandItem>
            ))}
          </CommandList>
        </Command>
        <FormError error={labels.error} />
      </PopoverContent>
    </Popover>
  );
}

type LinkedIssue = Page["issues"][number];

export function LinkedIssues({ page }: { page: Page }) {
  const editable = useCanEdit(page);
  if (page.issues.length === 0) return null;
  const removable = editable && page.issues.some((issue) => canUnlink(issue.origin));
  return (
    <Section title={t("wiki.issues.title")}>
      <ul>
        {page.issues.map((issue) => (
          <IssueRow
            key={issue.id}
            pageId={page.id}
            issue={issue}
            editable={editable}
            removable={removable}
          />
        ))}
      </ul>
    </Section>
  );
}

/** A link that comes from the text stays until the mention is removed. */
const canUnlink = (origin: PageIssueOrigin) => origin !== "mention";

interface IssueRowProps {
  pageId: string;
  issue: LinkedIssue;
  editable: boolean;
  /** Another row has a button at the end, so this one keeps the place for it. */
  removable: boolean;
}

function IssueRow({ pageId, issue, editable, removable }: IssueRowProps) {
  const project = useProjectDetail(issue.project_id);
  const link = usePageIssueLink(pageId);
  const status = project.data?.statuses.find((item) => item.id === issue.status_id);
  return (
    <li className="flex items-center gap-2">
      <button
        type="button"
        onClick={() => openIssue(issue.key)}
        className={cn(innerRowClass, "w-auto flex-1")}
      >
        {status ? <StatusIcon status={status} decorative /> : <span className="size-4 shrink-0" />}
        <span className="min-w-16 shrink-0 text-muted-foreground text-xs tabular-nums">
          {issue.key}
        </span>
        <span className="min-w-0 flex-1 truncate">{issue.title}</span>
        {status && <span className="shrink-0 text-muted-foreground text-xs">{status.name}</span>}
      </button>
      {removable &&
        (editable && canUnlink(issue.origin) ? (
          <IconButton
            edge="end"
            label={t("wiki.issues.unlink", { key: issue.key })}
            pending={
              link.isPending && link.variables.issueId === issue.id && !link.variables.linked
            }
            className="print:hidden"
            onClick={() => link.mutate({ issueId: issue.id, linked: false })}
          >
            <X aria-hidden="true" />
          </IconButton>
        ) : (
          <span className="-mr-1.5 size-7 shrink-0" />
        ))}
    </li>
  );
}

function LinkIssue({ page }: { page: Page }) {
  const wiki = useWiki();
  const [open, setOpen] = useState(false);
  const [search, setSearch] = useState("");
  const q = useDebounced(search.trim());
  const matches = useIssueMatches(wiki.workspaceId, q);
  const link = usePageIssueLink(page.id);
  const active = useActiveItem((matches.data?.items ?? []).map((issue) => issue.id));
  return (
    <Popover open={open} onOpenChange={setOpen}>
      <PopoverTrigger asChild>
        <Button variant="ghost" size="sm" aria-label={t("wiki.issues.link")}>
          <CircleDot aria-hidden="true" />
          {t("wiki.page.addIssue")}
        </Button>
      </PopoverTrigger>
      <PopoverContent align="start" collisionPadding={16} className="w-80 p-0">
        <Command {...active} shouldFilter={false} loop>
          <CommandInput
            value={search}
            onValueChange={setSearch}
            placeholder={t("wiki.issues.search")}
          />
          <CommandList>
            {q !== "" && !matches.isPending && <CommandEmpty>{t("common.noResults")}</CommandEmpty>}
            {matches.data?.items.map((issue) => (
              <CommandItem
                key={issue.id}
                value={issue.id}
                onSelect={() => {
                  link.mutate({ issueId: issue.id, linked: true });
                  setOpen(false);
                  setSearch("");
                }}
              >
                <span className="min-w-16 shrink-0 text-muted-foreground text-xs tabular-nums">
                  {issue.key}
                </span>
                <span className="truncate">{issue.title}</span>
              </CommandItem>
            ))}
          </CommandList>
        </Command>
        <FormError error={matches.error} />
      </PopoverContent>
    </Popover>
  );
}

/** The pages whose text leads here. */
export function LinkedFrom({ page }: { page: Page }) {
  if (page.linked_from.length === 0) return null;
  return (
    <Section title={t("wiki.linkedFrom.title")}>
      <ul>
        {page.linked_from.map((from) => (
          <li key={from.id}>
            <Link to="/p/$id" params={{ id: from.id }} className={innerRowClass}>
              <PageIcon icon={from.icon} />
              <span className="truncate">{from.title}</span>
            </Link>
          </li>
        ))}
      </ul>
    </Section>
  );
}

function AddFile({ page, pictures }: { page: Page; pictures: EditorPictures | null }) {
  const { upload } = usePageFiles(page.id);
  const input = useRef<HTMLInputElement>(null);
  const [busy, setBusy] = useState(false);
  const [failed, setFailed] = useState<unknown>(null);

  /** Pictures go into the text; other files stay attachments. */
  const send = async (files: File[]) => {
    setFailed(null);
    setBusy(true);
    try {
      const photos = files.filter((file) => pictureTypes.test(file.type));
      const others = files.filter((file) => !pictureTypes.test(file.type));
      if (photos.length > 0 && pictures) await pictures.upload(photos);
      else {
        for (const file of photos) {
          try {
            await upload.mutateAsync(file);
          } catch (error) {
            setFailed(error);
          }
        }
      }
      for (const file of others) {
        try {
          await upload.mutateAsync(file);
        } catch (error) {
          setFailed(error);
        }
      }
    } finally {
      setBusy(false);
    }
  };

  return (
    <>
      <input
        ref={input}
        type="file"
        multiple
        className="hidden"
        aria-label={t("wiki.files.add")}
        onChange={(event) => {
          const files = [...(event.target.files ?? [])];
          event.target.value = "";
          if (files.length > 0) void send(files);
        }}
      />
      <Button
        variant="ghost"
        size="sm"
        aria-label={t("wiki.files.add")}
        pending={busy || upload.isPending}
        onClick={() => input.current?.click()}
      >
        <Paperclip aria-hidden="true" />
        {t("wiki.page.addFile")}
      </Button>
      {failed !== null && (
        <div className="basis-full">
          <FormError error={failed} />
        </div>
      )}
    </>
  );
}

interface PageFilesProps {
  page: Page;
  /** The text on screen, with unsaved changes while the page is edited. */
  text?: string;
  /** Puts a picture that the text does not show back into it. */
  onPutInText?: (file: StoredFile) => void;
}

export function PageFiles({ page, text = page.body, onPutInText }: PageFilesProps) {
  const editable = useCanEdit(page);
  const { remove } = usePageFiles(page.id);
  const [removing, setRemoving] = useState<StoredFile | null>(null);
  const files = filesOutsideText(page.files, text);
  if (files.length === 0) return null;
  return (
    <Section title={t("wiki.files.title")}>
      <ul>
        {files.map((file) =>
          pictureTypes.test(file.mime_type) ? (
            <li key={file.id} className="grid min-w-0 gap-2 py-1">
              <a
                href={fileUrl(file.id)}
                target="_blank"
                rel="noopener noreferrer"
                className="block w-fit max-w-full rounded-sm outline-none focus-visible:ring-2 focus-visible:ring-ring"
              >
                <img
                  src={fileUrl(file.id)}
                  alt={file.name}
                  loading="lazy"
                  className="block h-auto max-h-60 w-auto max-w-full rounded-md object-contain"
                />
              </a>
              <div className="flex min-h-7 min-w-0 items-center gap-2">
                <span className="min-w-0 truncate text-muted-foreground text-xs">{file.name}</span>
                <span className="shrink-0 text-muted-foreground text-xs tabular-nums">
                  {formatBytes(file.size)}
                </span>
                {editable && onPutInText && (
                  <Button
                    variant="ghost"
                    size="sm"
                    className="ml-auto shrink-0"
                    onClick={() => onPutInText(file)}
                  >
                    {t("wiki.files.putInText")}
                  </Button>
                )}
                {editable && (
                  <IconButton
                    edge="end"
                    label={t("wiki.files.remove", { name: file.name })}
                    className={onPutInText ? undefined : "ml-auto"}
                    onClick={() => setRemoving(file)}
                  >
                    <Trash2 aria-hidden="true" />
                  </IconButton>
                )}
              </div>
            </li>
          ) : (
            <li key={file.id} className="flex min-h-9 items-center gap-2">
              <a
                href={fileUrl(file.id, { download: true })}
                download
                className="min-w-0 truncate rounded-sm underline decoration-foreground/30 underline-offset-4 outline-none hover:decoration-foreground focus-visible:ring-2 focus-visible:ring-ring"
              >
                {file.name}
              </a>
              <span className="ml-auto shrink-0 text-muted-foreground text-xs tabular-nums">
                {formatBytes(file.size)}
              </span>
              {editable && (
                <IconButton
                  edge="end"
                  label={t("wiki.files.remove", { name: file.name })}
                  onClick={() => setRemoving(file)}
                >
                  <Trash2 aria-hidden="true" />
                </IconButton>
              )}
            </li>
          ),
        )}
      </ul>
      <ConfirmDialog
        open={removing !== null}
        onOpenChange={(open) => !open && setRemoving(null)}
        title={t("wiki.files.removeTitle", { name: removing?.name ?? "" })}
        description={t("wiki.files.removeDescription")}
        confirmLabel={t("common.delete")}
        onConfirm={() => removing && remove.mutateAsync(removing.id)}
      />
    </Section>
  );
}
