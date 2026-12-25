import { useNavigate } from "@tanstack/react-router";
import { Archive, ChevronDown, ChevronRight, PencilLine } from "lucide-react";
import { type FormEvent, useEffect, useId, useRef, useState } from "react";
import { toast } from "sonner";
import { limits } from "@/api/limits";
import type { ImportedPage, Space, WikiImport } from "@/api/types";
import { type ImportPages, useImportPages, usePages } from "@/api/wiki";
import { LabeledChoice } from "@/components/choice";
import { FormError } from "@/components/error-state";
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
import { t } from "@/i18n";
import { formatBytes } from "@/lib/format";
import { cn } from "@/lib/utils";
import { IconMark } from "./icon-mark";
import { treeNameClass, treeRowClass } from "./measures";
import { PageIcon } from "./page-icon";
import { buildTree, expandedPages, flatten } from "./tree-data";

type Wiki = Pick<Space, "id"> & Partial<Space>;

interface ImportDialogProps {
  /** The wikis to choose from, one for the wiki that is open. null is closed. */
  spaces: Wiki[] | null;
  /** The wiki chosen at first. */
  initial?: string;
  onClose: () => void;
}

/** Makes pages from a Markdown file or a ZIP of them, after a look at what will come of it. */
export function ImportDialog({ spaces, initial, onClose }: ImportDialogProps) {
  const [importing, setImporting] = useState(false);
  return (
    <Dialog
      open={spaces !== null}
      onOpenChange={(open) => {
        if (!open && !importing) onClose();
      }}
    >
      <DialogContent className="sm:max-w-lg">
        <DialogHeader>
          <DialogTitle>{t("imports.title")}</DialogTitle>
          <DialogDescription>{t("imports.hint")}</DialogDescription>
        </DialogHeader>
        {spaces && (
          <ImportForm
            spaces={spaces}
            initial={initial}
            onImporting={setImporting}
            onClose={onClose}
          />
        )}
      </DialogContent>
    </Dialog>
  );
}

const newPage = "new";
const top = "top";

const isZip = (file: File) => !/\.(md|markdown)$/i.test(file.name);

/** The page that holds the new ones is named after the file. */
const nameOf = (file: File) =>
  (file.name.replace(/\.zip$/i, "").trim() || file.name).slice(0, limits.title);

function ImportForm({
  spaces,
  initial,
  onImporting,
  onClose,
}: {
  spaces: Wiki[];
  initial?: string;
  onImporting: (on: boolean) => void;
  onClose: () => void;
}) {
  const [spaceId, setSpaceId] = useState(initial ?? spaces[0]?.id ?? "");
  const [file, setFile] = useState<File | null>(null);
  const [place, setPlace] = useState<string | null>(null);
  const pages = usePages(spaceId);
  const preview = useImportPages(spaceId, { preview: true });
  const navigate = useNavigate();
  const importPages = useImportPages(spaceId, { preview: false });
  const fileField = useRef<HTMLInputElement>(null);
  const goneBack = useRef(false);

  // The button that had the focus is gone, and the field can take it only once it shows again.
  useEffect(() => {
    if (preview.data || !goneBack.current) return;
    goneBack.current = false;
    fileField.current?.focus();
  }, [preview.data]);

  const list = pages.data ?? [];
  // In a wiki with pages one new page around all makes it simple to take them away again.
  // A Markdown file is one page already.
  const around = !file || isZip(file);
  const chosen =
    place && (around || place !== newPage) ? place : around && list.length > 0 ? newPage : top;
  const tooLarge = file !== null && file.size > limits.wikiZipBytes;
  const input: ImportPages | null = file && {
    file,
    newPage: chosen === newPage ? nameOf(file) : undefined,
    parentId: chosen === newPage || chosen === top ? undefined : chosen,
  };

  const submit = (event: FormEvent) => {
    event.preventDefault();
    if (!input) return;
    if (!preview.data) {
      preview.mutate(input);
      return;
    }
    onImporting(true);
    importPages.mutate(input, {
      onSettled: () => onImporting(false),
      onSuccess: ({ pages: made, page_id: id }) => {
        toast.success(t("imports.done", { count: made.length }));
        onClose();
        if (!id) return;
        expandedPages.set({ ...expandedPages.get(), [id]: true });
        void navigate({ to: "/p/$id", params: { id } });
      },
    });
  };

  // Hidden and not gone during the preview, because a file field cannot be filled again.
  return (
    <form onSubmit={submit} className="contents">
      <DialogBody>
        <div hidden={Boolean(preview.data)} className="grid grid-cols-1 gap-4">
          <TextField
            ref={fileField}
            type="file"
            accept=".md,.markdown,.zip"
            label={t("imports.file")}
            description={t("imports.fileHint", { size: formatBytes(limits.wikiZipBytes) })}
            error={tooLarge ? t("planning.transfer.tooLarge") : undefined}
            disabled={preview.isPending}
            onChange={(event) => {
              setFile(event.target.files?.[0] ?? null);
              preview.reset();
            }}
          />
          {spaces.length > 1 && (
            <LabeledChoice
              label={t("imports.wiki")}
              value={spaceId}
              disabled={preview.isPending}
              onChange={(value) => {
                setSpaceId(value);
                setPlace(null);
                preview.reset();
              }}
              options={spaces.map((space) => ({ value: space.id, label: space.name ?? "" }))}
            />
          )}
          <LabeledChoice
            label={t("imports.place")}
            value={chosen}
            disabled={preview.isPending || pages.isPending}
            onChange={(value) => {
              setPlace(value);
              preview.reset();
            }}
            options={[
              ...(around
                ? [
                    {
                      value: newPage,
                      label: file
                        ? t("imports.place.newNamed", { name: nameOf(file) })
                        : t("imports.place.new"),
                    },
                  ]
                : []),
              { value: top, label: t("imports.place.top") },
              ...flatten(buildTree(list)).map(({ page, depth }) => ({
                value: page.id,
                label: `${"– ".repeat(depth)}${t("imports.place.below", { title: page.title })}`,
              })),
            ]}
          />
        </div>
        {preview.data && <Preview result={preview.data} />}
      </DialogBody>
      <FormError error={pages.error ?? preview.error ?? importPages.error} />
      {preview.data ? (
        <DialogFooter>
          <Button
            type="button"
            variant="outline"
            disabled={importPages.isPending}
            onClick={() => {
              goneBack.current = true;
              preview.reset();
              importPages.reset();
            }}
          >
            {t("imports.back")}
          </Button>
          <Button type="submit" pending={importPages.isPending}>
            {t("imports.submit", { count: preview.data.pages.length })}
          </Button>
        </DialogFooter>
      ) : (
        <DialogFooter>
          <Button type="button" variant="outline" onClick={onClose}>
            {t("common.cancel")}
          </Button>
          <Button
            type="submit"
            pending={preview.isPending}
            disabled={!file || tooLarge || !pages.data}
          >
            {t("imports.preview")}
          </Button>
        </DialogFooter>
      )}
    </form>
  );
}

function Preview({ result }: { result: WikiImport }) {
  // The button was disabled while it waited, so nothing has the focus. The next step begins here.
  const summary = useRef<HTMLParagraphElement>(null);
  useEffect(() => summary.current?.focus(), []);
  return (
    <>
      <div className="grid gap-2">
        <p
          ref={summary}
          tabIndex={-1}
          role="status"
          className="font-medium tabular-nums outline-none focus-visible:ring-0"
        >
          {result.files > 0
            ? t("imports.pagesAndFiles", {
                pages: t("imports.pages", { count: result.pages.length }),
                files: t("imports.files", { count: result.files }),
              })
            : t("imports.pages", { count: result.pages.length })}
        </p>
        <nav
          aria-label={t("imports.tree")}
          className="max-h-72 overflow-auto rounded-md border p-1 [@media(max-height:40rem)]:max-h-48"
        >
          <Branch nodes={treeOf(result.pages)} depth={0} />
        </nav>
      </div>
      <Notices result={result} />
    </>
  );
}

interface Node {
  page: ImportedPage;
  children: Node[];
}

function treeOf(pages: ImportedPage[]): Node[] {
  const nodes = new Map(pages.map((page) => [page.path, { page, children: [] as Node[] }]));
  const roots: Node[] = [];
  for (const node of nodes.values()) {
    const parent = node.page.parent === null ? undefined : nodes.get(node.page.parent);
    (parent ? parent.children : roots).push(node);
  }
  return roots;
}

/** Looks like the tree of a wiki. Compare TreeItem in page-tree.tsx. */
function Branch({ nodes, depth }: { nodes: Node[]; depth: number }) {
  return (
    <ul
      className={cn(
        "relative grid min-w-40 grid-cols-1 gap-px",
        depth > 0 &&
          "pl-6 before:absolute before:inset-y-0 before:left-4 before:w-px before:bg-border",
      )}
    >
      {nodes.map((node) => (
        <Leaf key={node.page.path} node={node} depth={depth} />
      ))}
    </ul>
  );
}

function Leaf({ node: { page, children }, depth }: { node: Node; depth: number }) {
  // Two levels are enough to see whether the order and the place are right.
  const [open, setOpen] = useState(depth === 0);
  return (
    <li>
      <div className={treeRowClass}>
        {children.length > 0 ? (
          <Button
            type="button"
            variant="ghost"
            size="icon-xs"
            aria-expanded={open}
            aria-label={t("imports.expand", { title: page.title })}
            onClick={() => setOpen(!open)}
          >
            <ChevronRight
              aria-hidden="true"
              className={cn(
                "transition-transform duration-(--motion-menu) ease-(--motion-ease)",
                open && "rotate-90",
              )}
            />
          </Button>
        ) : (
          <span className="size-6 shrink-0" />
        )}
        <span className={treeNameClass}>
          <PageIcon icon={page.icon} />
          <span title={page.title} className="truncate">
            {page.title}
          </span>
          {page.state === "draft" && <IconMark icon={PencilLine} label={t("wiki.state.draft")} />}
          {page.archived && <IconMark icon={Archive} label={t("wiki.state.archived")} />}
        </span>
      </div>
      {open && children.length > 0 && <Branch nodes={children} depth={depth + 1} />}
    </li>
  );
}

/** What does not come over as it is in the ZIP. */
function Notices({ result }: { result: WikiImport }) {
  const notes = [
    result.wiki_links > 0 && t("imports.wikiLinks", { count: result.wiki_links }),
    result.settings > 0 && t("imports.settings", { count: result.settings }),
    result.confirmed > 0 && t("imports.confirmed", { count: result.confirmed }),
  ].filter((note) => note !== false);
  if (result.missing_count + result.left_out_count + notes.length === 0) return null;
  return (
    <ul className="grid grid-cols-1 gap-1 text-muted-foreground">
      <Folded
        count={result.missing_count}
        title={t("imports.missing", { count: result.missing_count })}
        items={result.missing.map((link) => [link.target, link.path])}
      />
      <Folded
        count={result.left_out_count}
        title={t("imports.leftOut", { count: result.left_out_count })}
        items={result.left_out.map((file) => [file.path, t(`imports.reason.${file.reason}`)])}
      />
      {notes.map((note) => (
        <li key={note} className="py-1">
          {note}
        </li>
      ))}
    </ul>
  );
}

/** One line that opens a list of two columns. The server sends only the first of very many. */
function Folded({
  count,
  title,
  items,
}: {
  count: number;
  title: string;
  items: [string, string][];
}) {
  const [open, setOpen] = useState(false);
  const id = useId();
  if (count === 0) return null;
  return (
    <li className="min-w-0">
      <Button
        type="button"
        variant="ghost"
        size="sm"
        edge="start"
        aria-expanded={open}
        aria-controls={id}
        className="font-normal text-muted-foreground"
        onClick={() => setOpen(!open)}
      >
        {title}
        <ChevronDown
          aria-hidden="true"
          className={cn(
            "transition-transform duration-(--motion-menu) ease-(--motion-ease)",
            open && "rotate-180",
          )}
        />
      </Button>
      <ul id={id} hidden={!open} className="mt-1 max-h-40 overflow-y-auto">
        {items.map(([name, detail], index) => (
          // biome-ignore lint/suspicious/noArrayIndexKey: the same link can stand twice on a page
          <li key={index} className="grid grid-cols-2 gap-4 py-0.5">
            <span className="break-words text-foreground">{name}</span>
            <span className="break-words">{detail}</span>
          </li>
        ))}
        {count > items.length && (
          <li className="py-0.5">{t("imports.more", { count: count - items.length })}</li>
        )}
      </ul>
    </li>
  );
}
