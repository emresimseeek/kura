import {
  DndContext,
  type DragEndEvent,
  type DragMoveEvent,
  DragOverlay,
  type DragStartEvent,
  MouseSensor,
  pointerWithin,
  TouchSensor,
  useDraggable,
  useDroppable,
  useSensor,
  useSensors,
} from "@dnd-kit/core";
import { Link } from "@tanstack/react-router";
import { Archive, ChevronRight, FileCode2, Globe, ListX, PencilLine, Plus } from "lucide-react";
import { type ReactElement, useId, useRef, useState } from "react";
import { createPortal } from "react-dom";
import type { PageNode } from "@/api/types";
import { useMovePage, usePages } from "@/api/wiki";
import { ConfirmDialog } from "@/components/confirm-dialog";
import { EmptyState } from "@/components/empty-state";
import { ErrorState } from "@/components/error-state";
import { IconButton } from "@/components/icon-button";
import { ScrollArea } from "@/components/layout";
import {
  cancelActiveGlide,
  glideDroppedCard,
  LiftedOverlay,
  type OverlayMotionHandle,
} from "@/components/lifted-overlay";
import { Button } from "@/components/ui/button";
import { Checkbox } from "@/components/ui/checkbox";
import { Label } from "@/components/ui/label";
import { Tooltip, TooltipContent, TooltipTrigger } from "@/components/ui/tooltip";
import { missingName } from "@/features/standards";
import { t } from "@/i18n";
import { cn } from "@/lib/utils";
import { IconMark } from "./icon-mark";
import { ImportDialog } from "./import-dialog";
import {
  treeHeadClass,
  treeListClass,
  treeNameClass,
  treeNavClass,
  treeOptionsClass,
  treeRowClass,
} from "./measures";
import { NewPageDialog } from "./new-page-dialog";
import { PageActions } from "./page-actions";
import { PageIcon } from "./page-icon";
import { PublicMark } from "./public-mark";
import { TreeRowsSkeleton } from "./skeletons";
import { usePageLink, useWiki } from "./space";
import {
  ancestors,
  becomesPublic,
  buildTree,
  expandedPages,
  isWithin,
  type TreeNode,
} from "./tree-data";

type Zone = "before" | "inside" | "after";
interface Target {
  id: string;
  zone: Zone;
}

/** Where a dragged page is let go. Without after_id it goes into the parent, at its end. */
interface Drop {
  id: string;
  parent_id: string;
  after_id?: string;
}

/** Opens a page that another one was put into. */
function unfold({ parent_id, after_id }: Drop) {
  if (after_id === undefined) expandedPages.set({ ...expandedPages.get(), [parent_id]: true });
}

/** The upper and lower quarter of a row place a page beside it, the middle places it inside. */
function dropTarget(event: DragMoveEvent | DragEndEvent): Target | null {
  const { over, delta, activatorEvent } = event;
  if (!over) return null;
  const start =
    activatorEvent instanceof MouseEvent
      ? activatorEvent.clientY
      : (activatorEvent as TouchEvent).touches[0]?.clientY;
  if (start === undefined) return null;
  const position = (start + delta.y - over.rect.top) / over.rect.height;
  const zone = position < 0.25 ? "before" : position > 0.75 ? "after" : "inside";
  return { id: String(over.id), zone };
}

export function PageTree({ currentId }: { currentId?: string }) {
  const wiki = useWiki();
  const [showArchived, setShowArchived] = useState(false);
  const [onlyIncomplete, setOnlyIncomplete] = useState(false);
  const [creating, setCreating] = useState(false);
  const [importing, setImporting] = useState(false);
  const pages = usePages(wiki.spaceId, true);
  const move = useMovePage();
  const [target, setTarget] = useState<Target | null>(null);
  const [activePage, setActivePage] = useState<PageNode | null>(null);
  // A drop that would publish something waits here until it is confirmed.
  const [held, setHeld] = useState<Drop | null>(null);
  const overlayMotion = useRef<OverlayMotionHandle>(null);
  // Mouse and touch only. The keyboard uses "Move to" in the menu of a page.
  const sensors = useSensors(
    useSensor(MouseSensor, { activationConstraint: { distance: 6 } }),
    useSensor(TouchSensor, { activationConstraint: { delay: 250, tolerance: 6 } }),
  );
  const all = pages.data ?? [];
  const someArchived = all.some((page) => page.archived_at !== null);
  const list = showArchived ? all : all.filter((page) => page.archived_at === null);
  // Incomplete pages are found faster without the pages around them.
  const filtered = wiki.standardsOn && onlyIncomplete;
  const incomplete = list.filter((page) => page.standard_missing.length > 0);
  const tree = filtered ? incomplete.map((page) => ({ page, children: [] })) : buildTree(list);
  const openByDefault = new Set(ancestors(list, currentId).map((page) => page.id));

  const allowed = (dragged: string, next: Target | null) =>
    next && !isWithin(list, next.id, dragged) ? next : null;

  const glidePage = (
    pageId: string,
    options: {
      kind: "drop" | "cancel" | "unchanged";
      expectedParent: string;
      expectedAfter?: string;
      morph?: "exact" | "fade";
    },
  ) => {
    const snapshot = overlayMotion.current?.read();
    if (!snapshot) return;
    glideDroppedCard({
      id: pageId,
      snapshot,
      kind: options.kind,
      findTarget: () =>
        document.querySelector<HTMLElement>(`[data-page-id="${CSS.escape(pageId)}"]`),
      isInExpectedCell: (el) => {
        if (el.getAttribute("data-parent-id") !== options.expectedParent) return false;
        if (
          options.expectedAfter !== undefined &&
          el.getAttribute("data-after-id") !== options.expectedAfter
        ) {
          return false;
        }
        return true;
      },
      morph: options.morph ?? "exact",
    });
  };

  const start = (event: DragStartEvent) => {
    cancelActiveGlide();
    setActivePage(list.find((page) => page.id === String(event.active.id)) ?? null);
  };

  const cancel = () => {
    if (activePage) {
      glidePage(activePage.id, {
        kind: "cancel",
        expectedParent: activePage.parent_id ?? "",
      });
    }
    setTarget(null);
    setActivePage(null);
  };

  const drop = (event: DragEndEvent) => {
    setTarget(null);
    const dragged = String(event.active.id);
    const movedPage = list.find((page) => page.id === dragged);
    const next = allowed(dragged, dropTarget(event));
    const over = list.find((page) => page.id === next?.id);
    if (!next || !over) {
      glidePage(dragged, {
        kind: "cancel",
        expectedParent: movedPage?.parent_id ?? "",
      });
      setActivePage(null);
      return;
    }
    const inside = next.zone === "inside";
    const siblings = list.filter(
      (page) => page.parent_id === over.parent_id && page.id !== dragged,
    );
    const index = siblings.findIndex((page) => page.id === over.id);
    const afterId = next.zone === "after" ? over.id : (siblings[index - 1]?.id ?? "");
    const change: Drop = inside
      ? { id: dragged, parent_id: over.id }
      : { id: dragged, parent_id: over.parent_id ?? "", after_id: afterId };

    const place = (parentId: string | null | undefined) => ({
      wikiPublic: wiki.isPublic === true,
      parent: all.find((page) => page.id === parentId),
    });
    if (becomesPublic(all, dragged, place(movedPage?.parent_id), place(change.parent_id))) {
      // It goes back to where it was until somebody says yes.
      glidePage(dragged, { kind: "cancel", expectedParent: movedPage?.parent_id ?? "" });
      setActivePage(null);
      setHeld(change);
      return;
    }
    unfold(change);
    move.mutate(change);
    glidePage(dragged, {
      kind: "drop",
      expectedParent: change.parent_id,
      ...(inside ? { morph: "fade" as const } : { expectedAfter: afterId }),
    });
    setActivePage(null);
  };

  return (
    <div className="flex min-h-0 flex-1 flex-col">
      <div data-edges="" className={treeHeadClass}>
        <h2 className="min-w-0 flex-1 truncate font-medium">{t("wiki.tree.title")}</h2>
        <PublicMark />
        {wiki.canWrite && (
          <IconButton edge="end" label={t("wiki.page.new")} onClick={() => setCreating(true)}>
            <Plus aria-hidden="true" />
          </IconButton>
        )}
      </div>
      <ScrollArea tabIndex={-1}>
        <nav aria-label={t("wiki.tree.title")} data-edges="" className={treeNavClass}>
          {pages.isPending && <TreeRowsSkeleton />}
          {pages.isError && <ErrorState error={pages.error} onRetry={() => void pages.refetch()} />}
          {pages.data && list.length === 0 && (
            <EmptyState
              title={t("wiki.tree.empty")}
              description={t("wiki.tree.emptyDescription")}
              action={
                wiki.canWrite ? (
                  <div className="grid gap-2">
                    <Button variant="outline" onClick={() => setCreating(true)}>
                      {t("wiki.page.create")}
                    </Button>
                    <Button variant="outline" onClick={() => setImporting(true)}>
                      {t("imports.title")}
                    </Button>
                  </div>
                ) : undefined
              }
            />
          )}
          {filtered && list.length > 0 && incomplete.length === 0 && (
            <p className="py-1 text-muted-foreground">{t("standards.filter.noPages")}</p>
          )}
          <DndContext
            sensors={sensors}
            collisionDetection={pointerWithin}
            onDragStart={start}
            onDragMove={(event) => setTarget(allowed(String(event.active.id), dropTarget(event)))}
            onDragCancel={cancel}
            onDragEnd={drop}
          >
            <ul className={treeListClass}>
              {tree.map((node, index) => (
                <TreeItem
                  key={node.page.id}
                  node={node}
                  afterId={tree[index - 1]?.page.id ?? ""}
                  currentId={currentId}
                  openByDefault={openByDefault}
                  target={target}
                />
              ))}
            </ul>
            {createPortal(
              <DragOverlay dropAnimation={null} transition="none">
                {activePage && (
                  <LiftedOverlay motionRef={overlayMotion} className="rounded-md">
                    <div className="flex h-8 max-w-60 items-center gap-2 rounded-md border bg-popover px-2 text-popover-foreground text-sm">
                      <TreePageIcon page={activePage} />
                      <span className="truncate">{activePage.title}</span>
                    </div>
                  </LiftedOverlay>
                )}
              </DragOverlay>,
              document.body,
            )}
          </DndContext>
        </nav>
      </ScrollArea>
      {(wiki.standardsOn || someArchived) && (
        <div data-edges="" className={treeOptionsClass}>
          {wiki.standardsOn && (
            <TreeOption
              label={t("standards.filter.pages")}
              checked={onlyIncomplete}
              onChange={setOnlyIncomplete}
            />
          )}
          {someArchived && (
            <TreeOption
              label={t("wiki.tree.showArchived")}
              checked={showArchived}
              onChange={setShowArchived}
            />
          )}
        </div>
      )}
      <ConfirmDialog
        open={held !== null}
        onOpenChange={(open) => !open && setHeld(null)}
        destructive={false}
        title={t("wiki.move.title")}
        description={t("wiki.move.becomesPublic")}
        confirmLabel={t("wiki.move.submit")}
        onConfirm={async () => {
          if (!held) return;
          await move.mutateAsync(held);
          unfold(held);
        }}
      />
      <NewPageDialog parentId={creating ? "" : null} onClose={() => setCreating(false)} />
      <ImportDialog
        spaces={importing ? [{ id: wiki.spaceId }] : null}
        onClose={() => setImporting(false)}
      />
    </div>
  );
}

function TreeOption({
  label,
  checked,
  onChange,
}: {
  label: string;
  checked: boolean;
  onChange: (on: boolean) => void;
}) {
  const id = useId();
  return (
    <div className="flex items-center gap-2">
      <Checkbox id={id} checked={checked} onCheckedChange={(on) => onChange(on === true)} />
      <Label htmlFor={id} className="font-normal text-muted-foreground">
        {label}
      </Label>
    </div>
  );
}

interface TreeItemProps {
  node: TreeNode;
  afterId: string;
  currentId?: string;
  openByDefault: Set<string>;
  target: Target | null;
}

function TreeItem({ node, afterId, currentId, openByDefault, target }: TreeItemProps) {
  const { page, children } = node;
  const wiki = useWiki();
  const link = usePageLink();
  const states = expandedPages.use();
  const open = states[page.id] ?? openByDefault.has(page.id);
  const drag = useDraggable({ id: page.id, disabled: !wiki.canWrite });
  const drop = useDroppable({ id: page.id, disabled: !wiki.canWrite });
  const zone = target?.id === page.id ? target.zone : null;

  return (
    <li>
      <div
        ref={(element) => {
          drag.setNodeRef(element);
          drop.setNodeRef(element);
        }}
        data-page-id={page.id}
        data-parent-id={page.parent_id ?? ""}
        data-after-id={afterId}
        {...drag.listeners}
        className={cn(
          treeRowClass,
          "group relative hover:bg-muted lg:h-auto lg:min-h-8 lg:items-start lg:py-1",
          // Not a heavier font: its letters are wider, so a name could take a second line when opened.
          page.id === currentId && "bg-muted [-webkit-text-stroke:0.35px]",
          drag.isDragging && "opacity-50",
          zone === "inside" && "outline-2 outline-ring",
        )}
      >
        {(zone === "before" || zone === "after") && (
          <span
            aria-hidden="true"
            className={cn(
              "absolute inset-x-0 h-0.5 bg-primary",
              zone === "before" ? "-top-px" : "-bottom-px",
            )}
          />
        )}
        {children.length > 0 ? (
          <Button
            variant="ghost"
            size="icon-xs"
            aria-expanded={open}
            aria-label={t("wiki.tree.expand", { title: page.title })}
            onClick={() => expandedPages.set({ ...states, [page.id]: !open })}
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
        <FullName name={page.title}>
          <Link
            {...link(page.id)}
            draggable={false}
            aria-current={page.id === currentId ? "page" : undefined}
            className={cn(
              treeNameClass,
              "outline-none lg:-my-1 lg:h-auto lg:items-start lg:py-1.5 focus-visible:ring-2 focus-visible:ring-ring focus-visible:ring-inset",
            )}
          >
            <TreePageIcon page={page} className="lg:mt-0.5" />
            {/* A second line beside a page, where names that begin alike could not be told apart. */}
            <span
              data-name=""
              className={cn(
                "min-w-0 leading-5 max-lg:truncate lg:line-clamp-2 lg:text-balance",
                page.replaced_by && "text-muted-foreground",
              )}
            >
              {page.title}
              {page.replaced_by && <span className="sr-only"> ({t("wiki.state.replaced")})</span>}
            </span>
            {page.state === "draft" && <IconMark icon={PencilLine} label={t("wiki.state.draft")} />}
            {page.standard_missing.length > 0 && <IncompleteMark page={page} />}
            {page.archived_at !== null && (
              <IconMark icon={Archive} label={t("wiki.state.archived")} />
            )}
          </Link>
        </FullName>
        {/* Under a public wiki the mark above the list says it for every page. */}
        {page.is_public && !wiki.isPublic && <RowMark page={page} />}
        {wiki.canWrite && (
          <PageActions
            page={page}
            current={page.id === currentId}
            className="opacity-0 focus-visible:opacity-100 group-hover:opacity-100 aria-expanded:opacity-100 pointer-coarse:opacity-100"
          />
        )}
      </div>
      {open && children.length > 0 && (
        // 24 px for each level, with a line below the middle of the arrow.
        <ul className="relative grid grid-cols-1 gap-px pl-6 before:absolute before:inset-y-0 before:left-4 before:w-px before:bg-border">
          {children.map((child, index) => (
            <TreeItem
              key={child.page.id}
              node={child}
              afterId={children[index - 1]?.page.id ?? ""}
              currentId={currentId}
              openByDefault={openByDefault}
              target={target}
            />
          ))}
        </ul>
      )}
    </li>
  );
}

/** A page that everyone can read, with the way to what they see. */
function RowMark({ page }: { page: PageNode }) {
  const { spaceId } = useWiki();
  return (
    <Link
      to="/public/spaces/$spaceId/pages/$pageId"
      params={{ spaceId, pageId: page.id }}
      draggable={false}
      title={t("wiki.public.markHint")}
      aria-label={t("wiki.public.page.mark", { title: page.title })}
      className="flex size-6 shrink-0 items-center justify-center self-center rounded-sm text-muted-foreground outline-none hover:text-foreground focus-visible:ring-2 focus-visible:ring-ring lg:self-start"
    >
      <Globe aria-hidden="true" className="size-3.5" />
    </Link>
  );
}

/** Shows a name in full beside the list on hover and focus, where the row cuts it off. */
function FullName({ name, children }: { name: string; children: ReactElement }) {
  const [open, setOpen] = useState(false);
  const link = useRef<HTMLButtonElement>(null);
  const isCut = () => {
    const text = link.current?.querySelector("[data-name]");
    if (!text) return false;
    return text.scrollWidth > text.clientWidth || text.scrollHeight > text.clientHeight;
  };
  return (
    <Tooltip open={open} onOpenChange={(next) => setOpen(next && isCut())}>
      <TooltipTrigger ref={link} asChild>
        {children}
      </TooltipTrigger>
      {/* Past the button at the end of the row. */}
      <TooltipContent side="right" sideOffset={36}>
        {name}
      </TooltipContent>
    </Tooltip>
  );
}

/** It names what is missing. */
function IncompleteMark({ page }: { page: PageNode }) {
  const names = page.standard_missing.map((item) => missingName(item)).join(", ");
  return <IconMark icon={ListX} label={t("issues.mark.missing", { names })} />;
}

function TreePageIcon({ page, className }: { page: PageNode; className?: string }) {
  if (page.kind === "html" && page.icon === "") {
    return (
      <FileCode2
        aria-hidden="true"
        className={cn("size-4 shrink-0 text-muted-foreground", className)}
      />
    );
  }
  return <PageIcon icon={page.icon} className={className} />;
}
