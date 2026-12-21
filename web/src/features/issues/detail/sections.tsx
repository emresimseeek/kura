import { keepPreviousData, useQuery } from "@tanstack/react-query";
import { Link } from "@tanstack/react-router";
import { Download, FileText, Link2, Paperclip, Plus, Trash2, Unlink } from "lucide-react";
import { type DragEvent, type FormEvent, useRef, useState } from "react";
import { toast } from "sonner";
import { api, fileUrl } from "@/api/client";
import {
  useAddIssueLink,
  useCreateIssue,
  useDeleteFile,
  useDeleteIssueLink,
  useLinkPage,
  useUploadFile,
} from "@/api/issues";
import { keys } from "@/api/keys";
import type {
  Issue,
  IssueDetail,
  IssueLinkKind,
  ProjectDetail,
  SearchResult,
  StoredFile,
} from "@/api/types";
import { ConfirmDialog } from "@/components/confirm-dialog";
import { FormError } from "@/components/error-state";
import { IconButton } from "@/components/icon-button";
import { Button } from "@/components/ui/button";
import {
  Command,
  CommandEmpty,
  CommandInput,
  CommandItem,
  CommandList,
} from "@/components/ui/command";
import {
  DropdownMenu,
  DropdownMenuContent,
  DropdownMenuItem,
  DropdownMenuTrigger,
} from "@/components/ui/dropdown-menu";
import { Input } from "@/components/ui/input";
import { Popover, PopoverContent, PopoverTrigger } from "@/components/ui/popover";
import { useDebounced } from "@/hooks/use-debounced";
import { t } from "@/i18n";
import { errorMessage } from "@/lib/errors";
import { formatBytes, formatNumber } from "@/lib/format";
import { cn } from "@/lib/utils";
import type { Lookup } from "../lookup";
import { IssuePicker } from "../property-pickers";
import { RelatedIssue, Section } from "./parts";

interface SectionProps {
  issue: IssueDetail;
  lookup: Lookup;
  editable: boolean;
}

export function SubIssues({
  issue,
  project,
  lookup,
  editable,
}: SectionProps & { project: ProjectDetail }) {
  const [adding, setAdding] = useState(false);
  const level = lookup.type(issue)?.level;
  // Epics hold normal issues, and those hold subtasks.
  const childType =
    project.types.find((type) => type.level === (level === "epic" ? "standard" : "subtask")) ??
    project.types.find((type) => type.level === "standard");
  if (level === "subtask") return null;

  const done = formatNumber(issue.child_done_count);
  return (
    <Section
      title={t("issues.children.title")}
      detail={issue.child_count > 0 ? `${done}/${formatNumber(issue.child_count)}` : undefined}
      action={
        editable && (
          <IconButton label={t("issues.children.add")} onClick={() => setAdding(true)}>
            <Plus aria-hidden="true" />
          </IconButton>
        )
      }
    >
      {issue.children.length > 0 && (
        <ul>
          {issue.children.map((child) => (
            <RelatedIssue key={child.id} issue={child} lookup={lookup} />
          ))}
        </ul>
      )}
      {adding && childType && (
        <NewChild parent={issue} typeId={childType.id} onDone={() => setAdding(false)} />
      )}
    </Section>
  );
}

/** Stays open after each new sub-issue, so several can be typed in a row. */
function NewChild({
  parent,
  typeId,
  onDone,
}: {
  parent: Issue;
  typeId: string;
  onDone: () => void;
}) {
  const create = useCreateIssue();
  const [title, setTitle] = useState("");

  const submit = (event: FormEvent) => {
    event.preventDefault();
    if (!title.trim()) return;
    create.mutate(
      {
        projectId: parent.project_id,
        title: title.trim(),
        type_id: typeId,
        parent_id: parent.id,
        sprint_id: parent.sprint_id ?? undefined,
      },
      { onSuccess: () => setTitle("") },
    );
  };

  return (
    <form onSubmit={submit} className="grid gap-2">
      <div className="flex gap-2">
        <Input
          autoFocus
          maxLength={300}
          aria-label={t("issues.children.titleLabel")}
          placeholder={t("issues.children.titleLabel")}
          value={title}
          onChange={(event) => setTitle(event.target.value)}
          onKeyDown={(event) => event.key === "Escape" && onDone()}
        />
        <Button type="submit" variant="outline" pending={create.isPending}>
          {t("issues.children.create")}
        </Button>
        <Button type="button" variant="ghost" onClick={onDone}>
          {t("common.close")}
        </Button>
      </div>
      <FormError error={create.error} />
    </form>
  );
}

const linkKinds: readonly IssueLinkKind[] = [
  "blocked_by",
  "blocks",
  "relates",
  "duplicates",
  "duplicated_by",
];

export function LinkedIssues({ issue, lookup, editable }: SectionProps) {
  const add = useAddIssueLink();
  const remove = useDeleteIssueLink();
  const [kind, setKind] = useState<IssueLinkKind | null>(null);
  const links = [...issue.links].sort(
    (a, b) => linkKinds.indexOf(a.kind) - linkKinds.indexOf(b.kind),
  );

  return (
    <Section
      title={t("issues.links.title")}
      action={
        editable && (
          <DropdownMenu>
            <DropdownMenuTrigger asChild>
              <Button variant="ghost" size="icon-sm" aria-label={t("issues.links.add")}>
                <Plus aria-hidden="true" />
              </Button>
            </DropdownMenuTrigger>
            <DropdownMenuContent align="end" className="w-48">
              {linkKinds.map((item) => (
                <DropdownMenuItem key={item} onSelect={() => setKind(item)}>
                  {t(`issues.links.${item}`)}
                </DropdownMenuItem>
              ))}
            </DropdownMenuContent>
          </DropdownMenu>
        )
      }
    >
      {links.length > 0 && (
        <ul>
          {links.map((link) => (
            <RelatedIssue
              key={link.id}
              issue={link.issue}
              lookup={lookup}
              prefix={
                <span className="w-28 shrink-0 truncate text-muted-foreground text-xs">
                  {t(`issues.links.${link.kind}`)}
                </span>
              }
              removeLabel={t("issues.links.remove", { key: link.issue.key })}
              onRemove={editable ? () => remove.mutate(link.id) : undefined}
            />
          ))}
        </ul>
      )}
      {kind && (
        <div className="flex items-center gap-2">
          <span className="text-muted-foreground">{t(`issues.links.${kind}`)}</span>
          <IssuePicker
            label={t("issues.links.choose")}
            exclude={[issue.id, ...links.map((link) => link.issue.id)]}
            onSelect={(target) => {
              if (target) add.mutate({ id: issue.id, kind, target: target.id });
              setKind(null);
            }}
            trigger={
              <Button autoFocus variant="outline" pending={add.isPending}>
                <Link2 aria-hidden="true" />
                {t("issues.links.choose")}
              </Button>
            }
          />
          <Button variant="ghost" onClick={() => setKind(null)}>
            {t("common.cancel")}
          </Button>
        </div>
      )}
    </Section>
  );
}

/** Wiki pages that mention the issue, were linked by hand, or that it was made from. */
export function LinkedPages({ issue, lookup, editable }: SectionProps) {
  const link = useLinkPage();
  return (
    <Section
      title={t("issues.pages.title")}
      action={
        editable && (
          <PagePicker
            workspaceId={lookup.workspaceId}
            exclude={issue.pages.map((page) => page.id)}
            onSelect={(pageId) => link.mutate({ pageId, issueId: issue.id })}
          />
        )
      }
    >
      {issue.pages.length > 0 && (
        <ul>
          {issue.pages.map((page) => (
            <li
              key={page.id}
              className="relative flex h-8 items-center gap-2 rounded-md px-1.5 hover:bg-muted/60"
            >
              <FileText aria-hidden="true" className="size-4 shrink-0 text-muted-foreground" />
              <Link
                to="/p/$id"
                params={{ id: page.id }}
                className="min-w-0 flex-1 truncate after:absolute after:inset-0"
              >
                {page.title}
              </Link>
              <span className="shrink-0 text-muted-foreground text-xs">
                {t(`issues.pages.${page.origin}`)}
              </span>
              {editable && page.origin === "manual" && (
                <IconButton
                  size="icon-xs"
                  label={t("issues.pages.remove", { title: page.title })}
                  className="relative z-10 text-muted-foreground"
                  onClick={() => link.mutate({ pageId: page.id, issueId: issue.id, remove: true })}
                >
                  <Unlink aria-hidden="true" />
                </IconButton>
              )}
            </li>
          ))}
        </ul>
      )}
    </Section>
  );
}

function PagePicker({
  workspaceId,
  exclude,
  onSelect,
}: {
  workspaceId: string;
  exclude: string[];
  onSelect: (pageId: string) => void;
}) {
  const [open, setOpen] = useState(false);
  const [text, setText] = useState("");
  const q = useDebounced(text.trim());
  const query = { q, kind: "page" as const };
  const pages = useQuery({
    queryKey: keys.search(workspaceId, query),
    queryFn: ({ signal }) =>
      api.get<SearchResult[]>(`/workspaces/${workspaceId}/search`, query, signal),
    enabled: q.length >= 2,
    placeholderData: keepPreviousData,
  });
  const label = t("issues.pages.add");

  return (
    <Popover open={open} onOpenChange={setOpen}>
      <PopoverTrigger asChild>
        <Button variant="ghost" size="icon-sm" aria-label={label}>
          <Plus aria-hidden="true" />
        </Button>
      </PopoverTrigger>
      <PopoverContent align="end" className="w-80 p-0" aria-label={label}>
        <Command shouldFilter={false} loop>
          <CommandInput
            value={text}
            onValueChange={setText}
            placeholder={t("issues.pages.search")}
            aria-label={label}
          />
          <CommandList>
            {pages.isError && (
              <p role="alert" className="px-2 py-1.5 text-destructive">
                {errorMessage(pages.error)}
              </p>
            )}
            <CommandEmpty>
              {q.length < 2
                ? t("issues.pages.typeMore")
                : t(pages.isFetching ? "common.loading" : "common.noResults")}
            </CommandEmpty>
            {(q.length >= 2 ? (pages.data ?? []) : [])
              .filter((page) => !exclude.includes(page.id))
              .map((page) => (
                <CommandItem
                  key={page.id}
                  value={page.id}
                  onSelect={() => {
                    onSelect(page.id);
                    setOpen(false);
                    setText("");
                  }}
                >
                  <FileText aria-hidden="true" />
                  <span className="truncate">{page.title}</span>
                </CommandItem>
              ))}
          </CommandList>
        </Command>
      </PopoverContent>
    </Popover>
  );
}

export function Files({ issue, editable }: SectionProps) {
  const upload = useUploadFile(issue.id, { silent: true });
  const remove = useDeleteFile();
  const [deleting, setDeleting] = useState<StoredFile | null>(null);
  const [over, setOver] = useState(false);
  const input = useRef<HTMLInputElement>(null);

  const add = async (files: FileList | null) => {
    for (const file of files ?? []) {
      try {
        await upload.mutateAsync(file);
      } catch (error) {
        // The other files still go through.
        toast.error(t("issues.files.failed", { name: file.name }), {
          description: errorMessage(error),
        });
      }
    }
  };
  const drag = (event: DragEvent) => {
    if (!editable || !event.dataTransfer.types.includes("Files")) return;
    event.preventDefault();
    setOver(event.type === "dragover");
    if (event.type === "drop") void add(event.dataTransfer.files);
  };

  return (
    // biome-ignore lint/a11y/noStaticElementInteractions: dropping is an extra way to do what the button does
    <div
      onDragOver={drag}
      onDragLeave={drag}
      onDrop={drag}
      className={cn("rounded-lg", over && "ring-2 ring-ring")}
    >
      <Section
        title={t("issues.files.title")}
        detail={issue.files.length > 0 ? formatNumber(issue.files.length) : undefined}
        action={
          editable && (
            <>
              <input
                ref={input}
                type="file"
                multiple
                hidden
                onChange={(event) => {
                  void add(event.target.files).finally(() => {
                    if (input.current) input.current.value = "";
                  });
                }}
              />
              <Button
                variant="ghost"
                size="sm"
                pending={upload.isPending}
                onClick={() => input.current?.click()}
              >
                <Paperclip aria-hidden="true" />
                {t("issues.files.add")}
              </Button>
            </>
          )
        }
      >
        {over && <p className="px-1.5 text-muted-foreground">{t("issues.files.drop")}</p>}
        {issue.files.length > 0 && (
          <ul>
            {issue.files.map((file) => (
              <li key={file.id} className="flex h-8 items-center gap-2 px-1.5">
                {file.mime_type.startsWith("image/") ? (
                  <img
                    src={fileUrl(file.id)}
                    alt=""
                    loading="lazy"
                    className="size-5 shrink-0 rounded-sm border object-cover"
                  />
                ) : (
                  <Paperclip aria-hidden="true" className="size-4 shrink-0 text-muted-foreground" />
                )}
                <a
                  href={fileUrl(file.id)}
                  target="_blank"
                  rel="noreferrer"
                  className="min-w-0 flex-1 truncate hover:underline"
                >
                  {file.name}
                </a>
                <span className="shrink-0 text-muted-foreground text-xs tabular-nums">
                  {formatBytes(file.size)}
                </span>
                <Button asChild variant="ghost" size="icon-xs" className="text-muted-foreground">
                  <a
                    href={fileUrl(file.id, { download: true })}
                    aria-label={t("issues.files.download", { name: file.name })}
                    title={t("issues.files.download", { name: file.name })}
                  >
                    <Download aria-hidden="true" />
                  </a>
                </Button>
                {editable && (
                  <IconButton
                    size="icon-xs"
                    label={t("issues.files.delete")}
                    className="text-muted-foreground"
                    onClick={() => setDeleting(file)}
                  >
                    <Trash2 aria-hidden="true" />
                  </IconButton>
                )}
              </li>
            ))}
          </ul>
        )}
      </Section>
      <ConfirmDialog
        open={deleting !== null}
        onOpenChange={(open) => !open && setDeleting(null)}
        title={t("issues.files.delete")}
        description={t("issues.files.deleteDescription", { name: deleting?.name ?? "" })}
        confirmLabel={t("issues.files.delete")}
        onConfirm={() => deleting && remove.mutateAsync(deleting.id)}
      />
    </div>
  );
}
