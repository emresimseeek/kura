import { Link } from "@tanstack/react-router";
import { Check, Paperclip, Plus, Trash2, X } from "lucide-react";
import { useRef, useState } from "react";
import { fileUrl } from "@/api/client";
import { useLabels } from "@/api/labels";
import { useProjectDetail } from "@/api/projects";
import type { Page, PageIssueOrigin, StoredFile } from "@/api/types";
import { useIssueMatches, usePageFiles, usePageIssueLink, useUpdatePage } from "@/api/wiki";
import { ConfirmDialog } from "@/components/confirm-dialog";
import { FormError } from "@/components/error-state";
import { IconButton } from "@/components/icon-button";
import { StatusIcon } from "@/components/issue-icons";
import { ColorDot, LabelBadge } from "@/components/label-badge";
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
import { formatBytes } from "@/lib/format";
import { commandFilter } from "@/lib/text";
import { PageIcon } from "./page-icon";
import { useCanEdit, useWiki } from "./space";

export function Section({
  title,
  action,
  children,
}: {
  title: string;
  action?: React.ReactNode;
  children: React.ReactNode;
}) {
  return (
    <section className="grid grid-cols-1 gap-1.5">
      <div className="flex min-h-7 items-center justify-between gap-2">
        <h2 className="font-medium">{title}</h2>
        {action}
      </div>
      {children}
    </section>
  );
}

const nothing = (text: string) => <p className="text-muted-foreground">{text}</p>;

export function PageLabels({ page }: { page: Page }) {
  const wiki = useWiki();
  const editable = useCanEdit(page);
  const labels = useLabels(wiki.workspaceId);
  const update = useUpdatePage(page.id);
  const chosen = labels.data?.filter((label) => page.label_ids.includes(label.id)) ?? [];
  const toggle = (id: string) =>
    update.mutate({
      label_ids: page.label_ids.includes(id)
        ? page.label_ids.filter((item) => item !== id)
        : [...page.label_ids, id],
    });

  if (!editable && chosen.length === 0) return null;
  return (
    <div className="flex flex-wrap items-center gap-1.5">
      {chosen.map((label) => (
        <LabelBadge
          key={label.id}
          label={label}
          onRemove={editable ? () => toggle(label.id) : undefined}
        />
      ))}
      {editable && (
        <Popover>
          <PopoverTrigger asChild>
            <Button variant="ghost" size="xs" edge={chosen.length === 0 ? "start" : undefined}>
              <Plus aria-hidden="true" />
              {t("wiki.labels.add")}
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
      )}
    </div>
  );
}

type LinkedIssue = Page["issues"][number];

export function LinkedIssues({ page }: { page: Page }) {
  const editable = useCanEdit(page);
  return (
    <Section title={t("wiki.issues.title")} action={editable && <LinkIssue page={page} />}>
      {page.issues.length === 0 && nothing(t("wiki.issues.empty"))}
      <ul>
        {page.issues.map((issue) => (
          <IssueRow key={issue.id} pageId={page.id} issue={issue} editable={editable} />
        ))}
      </ul>
    </Section>
  );
}

/** A link that comes from the text stays until the mention is removed. */
const removable = (origin: PageIssueOrigin) => origin !== "mention";

interface IssueRowProps {
  pageId: string;
  issue: LinkedIssue;
  editable: boolean;
}

function IssueRow({ pageId, issue, editable }: IssueRowProps) {
  const project = useProjectDetail(issue.project_id);
  const link = usePageIssueLink(pageId);
  const status = project.data?.statuses.find((item) => item.id === issue.status_id);
  return (
    <li className="group flex min-h-8 items-center gap-2">
      <button
        type="button"
        onClick={() => openIssue(issue.key)}
        className="flex min-w-0 flex-1 items-center gap-2 rounded-md py-1 text-left outline-none hover:bg-muted focus-visible:ring-2 focus-visible:ring-ring"
      >
        {status && <StatusIcon status={status} decorative />}
        <span className="shrink-0 text-muted-foreground text-xs tabular-nums">{issue.key}</span>
        <span className="min-w-0 flex-1 truncate">{issue.title}</span>
        {status && <span className="shrink-0 text-muted-foreground text-xs">{status.name}</span>}
      </button>
      {editable && removable(issue.origin) && (
        <IconButton
          size="icon-xs"
          edge="end"
          label={t("wiki.issues.unlink", { key: issue.key })}
          onClick={() => link.mutate({ issueId: issue.id, linked: false })}
        >
          <X aria-hidden="true" />
        </IconButton>
      )}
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
        <Button variant="ghost" size="xs" edge="end">
          <Plus aria-hidden="true" />
          {t("wiki.issues.link")}
        </Button>
      </PopoverTrigger>
      <PopoverContent align="end" className="w-80 p-0">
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
                <span className="shrink-0 text-muted-foreground text-xs tabular-nums">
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

export function LinkedFrom({ page }: { page: Page }) {
  return (
    <Section title={t("wiki.linkedFrom.title")}>
      {page.linked_from.length === 0 && nothing(t("wiki.linkedFrom.empty"))}
      <ul>
        {page.linked_from.map((from) => (
          <li key={from.id}>
            <Link
              to="/p/$id"
              params={{ id: from.id }}
              className="flex min-h-8 items-center gap-2 rounded-md outline-none hover:bg-muted focus-visible:ring-2 focus-visible:ring-ring"
            >
              <PageIcon icon={from.icon} />
              <span className="truncate">{from.title}</span>
            </Link>
          </li>
        ))}
      </ul>
    </Section>
  );
}

export function PageFiles({ page }: { page: Page }) {
  const editable = useCanEdit(page);
  const { upload, remove } = usePageFiles(page.id);
  const [removing, setRemoving] = useState<StoredFile | null>(null);
  const input = useRef<HTMLInputElement>(null);
  return (
    <Section
      title={t("wiki.files.title")}
      action={
        editable && (
          <>
            <input
              ref={input}
              type="file"
              className="hidden"
              aria-label={t("wiki.files.add")}
              onChange={(event) => {
                const file = event.target.files?.[0];
                if (file) upload.mutate(file);
                event.target.value = "";
              }}
            />
            <Button
              variant="ghost"
              size="xs"
              edge="end"
              pending={upload.isPending}
              onClick={() => input.current?.click()}
            >
              <Paperclip aria-hidden="true" />
              {t("wiki.files.add")}
            </Button>
          </>
        )
      }
    >
      <FormError error={upload.error} />
      {page.files.length === 0 && nothing(t("wiki.files.empty"))}
      <ul>
        {page.files.map((file) => (
          <li key={file.id} className="flex min-h-8 items-center gap-2">
            <a
              href={fileUrl(file.id, { download: true })}
              download
              className="min-w-0 flex-1 truncate rounded-sm underline decoration-foreground/30 underline-offset-4 outline-none hover:decoration-foreground focus-visible:ring-2 focus-visible:ring-ring"
            >
              {file.name}
            </a>
            <span className="shrink-0 text-muted-foreground text-xs tabular-nums">
              {formatBytes(file.size)}
            </span>
            {editable && (
              <IconButton
                size="icon-xs"
                edge="end"
                label={t("wiki.files.remove", { name: file.name })}
                onClick={() => setRemoving(file)}
              >
                <Trash2 aria-hidden="true" />
              </IconButton>
            )}
          </li>
        ))}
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
