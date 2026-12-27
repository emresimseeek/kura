import { Link } from "@tanstack/react-router";
import { Download, FileText, Link2, Paperclip, Plus, Trash2, X } from "lucide-react";
import {
  type ComponentProps,
  type DragEvent,
  type FormEvent,
  type ReactElement,
  type ReactNode,
  useRef,
  useState,
} from "react";
import { toast } from "sonner";
import { fileUrl } from "@/api/client";
import {
  useAddIssueLink,
  useCreateIssue,
  useDeleteFile,
  useDeleteIssueLink,
  useLinkPage,
  useUploadFile,
} from "@/api/issues";
import { useSearchResults } from "@/api/planning";
import type { Issue, IssueDetail, IssueLinkKind, ProjectDetail, StoredFile } from "@/api/types";
import { ConfirmDialog } from "@/components/confirm-dialog";
import { FormError } from "@/components/error-state";
import { IconButton } from "@/components/icon-button";
import { Actions, innerRowClass } from "@/components/layout";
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
import { AddButton, type IssuePart, PartRow } from "@/features/issue-extras";
import { useActiveItem } from "@/hooks/use-active-item";
import { useDebounced } from "@/hooks/use-debounced";
import { t } from "@/i18n";
import { useUnsaved } from "@/lib/drafts";
import { errorMessage } from "@/lib/errors";
import { filesOutsideText } from "@/lib/files";
import { formatBytes, formatNumber } from "@/lib/format";
import type { Lookup } from "../lookup";
import { openNewIssue } from "../new-issue";
import { IssuePicker } from "../property-pickers";
import { RelatedIssue, Section } from "./parts";

interface SectionProps {
  issue: IssueDetail;
  lookup: Lookup;
  editable: boolean;
}

export function useSubIssuesPart(
  { issue, lookup, editable }: SectionProps,
  project: ProjectDetail,
): IssuePart {
  const [adding, setAdding] = useState(false);
  const level = lookup.type(issue)?.level;
  // Epics hold normal issues, and those hold subtasks.
  const childType =
    project.types.find((type) => type.level === (level === "epic" ? "standard" : "subtask")) ??
    project.types.find((type) => type.level === "standard");
  if (level === "subtask") return { add: null, section: null };

  const start = () => setAdding(true);
  if (issue.children.length === 0 && !adding) {
    const add = editable && <AddButton onClick={start}>{t("issues.children.add")}</AddButton>;
    return { add, section: null };
  }
  const done = formatNumber(issue.child_done_count);
  const section = (
    <Section
      title={t("issues.children.title")}
      detail={issue.child_count > 0 ? `${done}/${formatNumber(issue.child_count)}` : undefined}
      actions={
        editable && (
          <IconButton label={t("issues.children.add")} onClick={start}>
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
        <NewChild
          parent={issue}
          typeId={childType.id}
          needsMore={(project.required_fields[childType.id] ?? []).length > 0}
          onDone={() => setAdding(false)}
        />
      )}
    </Section>
  );
  return { add: null, section };
}

/**
 * Stays open after each new sub-issue, so several can be typed in a row. When a title is not enough,
 * the whole form asks for the rest.
 */
function NewChild({
  parent,
  typeId,
  needsMore,
  onDone,
}: {
  parent: Issue;
  typeId: string;
  /** New issues of the type need fields, such as dates. */
  needsMore: boolean;
  onDone: () => void;
}) {
  const create = useCreateIssue();
  const [title, setTitle] = useState("");
  useUnsaved(title.trim() !== "");

  const submit = async (event: FormEvent) => {
    event.preventDefault();
    if (!title.trim()) return;
    if (needsMore) {
      const created = await openNewIssue({
        projectId: parent.project_id,
        typeId,
        title: title.trim(),
        parentId: parent.id,
        sprintId: parent.sprint_id ?? undefined,
      });
      if (created) setTitle("");
      return;
    }
    const sent = title;
    create.mutate(
      {
        projectId: parent.project_id,
        title: sent.trim(),
        type_id: typeId,
        parent_id: parent.id,
        sprint_id: parent.sprint_id ?? undefined,
      },
      { onSuccess: () => setTitle((current) => (current === sent ? "" : current)) },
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
        <Button type="button" variant="ghost" onClick={onDone}>
          {t("common.close")}
        </Button>
        <Button type="submit" variant="outline" pending={create.isPending}>
          {t("issues.children.create")}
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

export function useLinkedIssuesPart({ issue, lookup, editable }: SectionProps): IssuePart {
  const add = useAddIssueLink();
  const remove = useDeleteIssueLink();
  const [kind, setKind] = useState<IssueLinkKind | null>(null);
  const links = [...issue.links].sort(
    (a, b) => linkKinds.indexOf(a.kind) - linkKinds.indexOf(b.kind),
  );

  const menu = (trigger: ReactElement, align: "start" | "end") => (
    <DropdownMenu>
      <DropdownMenuTrigger asChild>{trigger}</DropdownMenuTrigger>
      <DropdownMenuContent
        align={align}
        className="w-48"
        // The list of issues opens next and takes the focus.
        onCloseAutoFocus={(event) => kind && event.preventDefault()}
      >
        {linkKinds.map((item) => (
          <DropdownMenuItem key={item} onSelect={() => setKind(item)}>
            {t(`issues.links.${item}`)}
          </DropdownMenuItem>
        ))}
      </DropdownMenuContent>
    </DropdownMenu>
  );
  if (links.length === 0 && !kind) {
    const add = editable && menu(<AddButton>{t("issues.links.add")}</AddButton>, "start");
    return { add, section: null };
  }
  const section = (
    <Section
      title={t("issues.links.title")}
      actions={
        editable &&
        menu(
          <Button variant="ghost" size="icon-sm" aria-label={t("issues.links.add")}>
            <Plus aria-hidden="true" />
          </Button>,
          "end",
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
              kind={t(`issues.links.${link.kind}`)}
              removeLabel={t("issues.links.remove", { key: link.issue.key })}
              removePending={remove.isPending && remove.variables === link.id}
              onRemove={editable ? () => remove.mutate(link.id) : undefined}
            />
          ))}
        </ul>
      )}
      {kind && (
        <div className="flex items-center gap-2">
          <span className="text-muted-foreground">{t(`issues.links.${kind}`)}</span>
          <IssuePicker
            key={kind}
            defaultOpen
            onOpenChange={(open) => !open && setKind(null)}
            label={t("issues.links.choose")}
            exclude={[issue.id, ...links.map((link) => link.issue.id)]}
            onSelect={(target) => {
              if (target) add.mutate({ id: issue.id, kind, target: target.id });
            }}
            trigger={
              <Button variant="outline">
                <Link2 aria-hidden="true" />
                {t("issues.links.choose")}
              </Button>
            }
          />
        </div>
      )}
    </Section>
  );
  return { add: null, section };
}

/** Wiki pages that mention the issue, were linked by hand, or that it was made from. */
export function useLinkedPagesPart({ issue, lookup, editable }: SectionProps): IssuePart {
  const link = useLinkPage();
  const picker = (trigger: ReactElement, align: "start" | "end") => (
    <PagePicker
      workspaceId={lookup.workspaceId}
      exclude={issue.pages.map((page) => page.id)}
      onSelect={(pageId) => link.mutate({ pageId, issueId: issue.id })}
      trigger={trigger}
      align={align}
    />
  );
  if (issue.pages.length === 0) {
    const add = editable && picker(<AddButton>{t("issues.pages.add")}</AddButton>, "start");
    return { add, section: null };
  }
  const section = (
    <Section
      title={t("issues.pages.title")}
      actions={
        editable &&
        picker(
          <Button variant="ghost" size="icon-sm" aria-label={t("issues.pages.add")}>
            <Plus aria-hidden="true" />
          </Button>,
          "end",
        )
      }
    >
      <ul>
        {issue.pages.map((page) => (
          <PartRow
            key={page.id}
            icon={<FileText aria-hidden="true" />}
            kind={t(`issues.pages.${page.origin}`)}
            end={
              editable &&
              page.origin === "manual" && (
                <IconButton
                  size="icon-xs"
                  edge="end"
                  label={t("issues.pages.remove", { title: page.title })}
                  pending={
                    link.isPending &&
                    link.variables.pageId === page.id &&
                    Boolean(link.variables.remove)
                  }
                  className="relative z-10 text-muted-foreground print:hidden"
                  onClick={() => link.mutate({ pageId: page.id, issueId: issue.id, remove: true })}
                >
                  <X aria-hidden="true" />
                </IconButton>
              )
            }
          >
            <Link
              to="/p/$id"
              params={{ id: page.id }}
              className="min-w-0 flex-1 truncate after:absolute after:inset-0"
            >
              {page.title}
            </Link>
          </PartRow>
        ))}
      </ul>
    </Section>
  );
  return { add: null, section };
}

function PagePicker({
  workspaceId,
  exclude,
  onSelect,
  trigger,
  align,
}: {
  workspaceId: string;
  exclude: string[];
  onSelect: (pageId: string) => void;
  /** A button. It must accept a ref and click props. */
  trigger: ReactElement;
  align: "start" | "end";
}) {
  const [open, setOpen] = useState(false);
  const [text, setText] = useState("");
  const q = useDebounced(text.trim());
  const pages = useSearchResults(workspaceId, { q, kind: "page" }, 2);
  const label = t("issues.pages.add");
  const found =
    q.length >= 2 ? (pages.data ?? []).filter((page) => !exclude.includes(page.id)) : [];
  const active = useActiveItem(found.map((page) => page.id));

  return (
    <Popover open={open} onOpenChange={setOpen}>
      <PopoverTrigger asChild>{trigger}</PopoverTrigger>
      <PopoverContent align={align} className="w-80 p-0" aria-label={label}>
        <Command {...active} shouldFilter={false} loop>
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
            {found.map((page) => (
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

interface FilesPart extends IssuePart {
  /** Files can be dropped anywhere on the box that gets these. */
  zone: Pick<ComponentProps<"div">, "onDragOver" | "onDragLeave" | "onDrop" | "className">;
  /** Belongs into the box as well. */
  extra: ReactNode;
}

export function useFilesPart({ issue, editable }: SectionProps): FilesPart {
  const upload = useUploadFile(issue.id);
  const remove = useDeleteFile();
  const [deleting, setDeleting] = useState<StoredFile | null>(null);
  const [over, setOver] = useState(false);
  const input = useRef<HTMLInputElement>(null);
  /** Files that the description shows or links to are not listed again. */
  const files = filesOutsideText(issue.files, issue.description);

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
    const within = event.relatedTarget as Node | null;
    if (event.type === "dragleave" && event.currentTarget.contains(within)) return;
    setOver(event.type === "dragover");
    if (event.type === "drop") void add(event.dataTransfer.files);
  };
  const zone = {
    onDragOver: drag,
    onDragLeave: drag,
    onDrop: drag,
    className: over ? "rounded-sm outline-2 outline-ring outline-offset-8" : undefined,
  };
  const choose = () => input.current?.click();
  const extra = (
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
      <ConfirmDialog
        open={deleting !== null}
        onOpenChange={(open) => !open && setDeleting(null)}
        title={t("issues.files.delete")}
        description={t("issues.files.deleteDescription", { name: deleting?.name ?? "" })}
        confirmLabel={t("issues.files.delete")}
        onConfirm={() => deleting && remove.mutateAsync(deleting.id)}
      />
    </>
  );
  if (files.length === 0 && !over) {
    const button = editable && (
      <AddButton pending={upload.isPending} onClick={choose}>
        {t("issues.files.add")}
      </AddButton>
    );
    return { add: button, section: null, zone, extra };
  }
  const section = (
    <Section
      title={t("issues.files.title")}
      detail={files.length > 0 ? formatNumber(files.length) : undefined}
      actions={
        editable && (
          <IconButton label={t("issues.files.add")} pending={upload.isPending} onClick={choose}>
            <Plus aria-hidden="true" />
          </IconButton>
        )
      }
    >
      {over && <p className="text-muted-foreground">{t("issues.files.drop")}</p>}
      {files.length > 0 && (
        <ul>
          {files.map((file) => (
            <li key={file.id} className={innerRowClass}>
              {/* A picture and an icon take the same place. */}
              <span className="flex size-5 shrink-0 items-center justify-center text-muted-foreground">
                {file.mime_type.startsWith("image/") ? (
                  <img
                    src={fileUrl(file.id)}
                    alt=""
                    loading="lazy"
                    className="size-5 rounded-sm border object-cover"
                  />
                ) : (
                  <Paperclip aria-hidden="true" className="size-4" />
                )}
              </span>
              <a
                href={fileUrl(file.id)}
                target="_blank"
                rel="noreferrer"
                className="min-w-0 flex-1 truncate underline decoration-foreground/30 underline-offset-4 hover:decoration-foreground"
              >
                {file.name}
              </a>
              <span className="shrink-0 text-muted-foreground text-xs tabular-nums">
                {formatBytes(file.size)}
              </span>
              <Actions className="gap-0 text-muted-foreground">
                <Button asChild variant="ghost" size="icon-xs">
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
                    onClick={() => setDeleting(file)}
                  >
                    <Trash2 aria-hidden="true" />
                  </IconButton>
                )}
              </Actions>
            </li>
          ))}
        </ul>
      )}
    </Section>
  );
  return { add: null, section, zone, extra };
}
