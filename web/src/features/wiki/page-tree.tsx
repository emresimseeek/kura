import {
  DndContext,
  type DragEndEvent,
  type DragMoveEvent,
  MouseSensor,
  pointerWithin,
  TouchSensor,
  useDraggable,
  useDroppable,
  useSensor,
  useSensors,
} from "@dnd-kit/core";
import { Link } from "@tanstack/react-router";
import { Archive, ChevronRight, Download, ListX, type LucideIcon, Plus } from "lucide-react";
import { useId, useState } from "react";
import { apiUrl } from "@/api/client";
import type { PageNode } from "@/api/types";
import { useMovePage, usePages } from "@/api/wiki";
import { EmptyState } from "@/components/empty-state";
import { ErrorState } from "@/components/error-state";
import { IconButton } from "@/components/icon-button";
import { ListSkeleton } from "@/components/skeletons";
import { Button } from "@/components/ui/button";
import { Checkbox } from "@/components/ui/checkbox";
import { Label } from "@/components/ui/label";
import { missingName } from "@/features/standards";
import { t } from "@/i18n";
import { cn } from "@/lib/utils";
import { NewPageDialog } from "./new-page-dialog";
import { PageActions } from "./page-actions";
import { PageIcon } from "./page-icon";
import { usePageLink, useWiki } from "./space";
import { ancestors, buildTree, expandedPages, isWithin, type TreeNode } from "./tree-data";

type Zone = "before" | "inside" | "after";
interface Target {
  id: string;
  zone: Zone;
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
  const pages = usePages(wiki.spaceId, showArchived);
  const move = useMovePage();
  const [target, setTarget] = useState<Target | null>(null);
  // Mouse and touch only. The keyboard uses "Move to" in the menu of a page.
  const sensors = useSensors(
    useSensor(MouseSensor, { activationConstraint: { distance: 6 } }),
    useSensor(TouchSensor, { activationConstraint: { delay: 250, tolerance: 6 } }),
  );
  const list = pages.data ?? [];
  // Incomplete pages are found faster without the pages around them.
  const filtered = wiki.standardsOn && onlyIncomplete;
  const incomplete = list.filter((page) => page.standard_missing.length > 0);
  const tree = filtered ? incomplete.map((page) => ({ page, children: [] })) : buildTree(list);
  const openByDefault = new Set(ancestors(list, currentId).map((page) => page.id));

  const allowed = (dragged: string, next: Target | null) =>
    next && !isWithin(list, next.id, dragged) ? next : null;

  const drop = (event: DragEndEvent) => {
    setTarget(null);
    const dragged = String(event.active.id);
    const next = allowed(dragged, dropTarget(event));
    const over = list.find((page) => page.id === next?.id);
    if (!next || !over) return;
    if (next.zone === "inside") {
      expandedPages.set({ ...expandedPages.get(), [over.id]: true });
      move.mutate({ id: dragged, parent_id: over.id });
      return;
    }
    const siblings = list.filter(
      (page) => page.parent_id === over.parent_id && page.id !== dragged,
    );
    const index = siblings.findIndex((page) => page.id === over.id);
    move.mutate({
      id: dragged,
      parent_id: over.parent_id ?? "",
      after_id: next.zone === "after" ? over.id : (siblings[index - 1]?.id ?? ""),
    });
  };

  return (
    <div className="flex min-h-0 flex-1 flex-col">
      <div className="flex h-10 shrink-0 items-center gap-1 border-b px-(--gutter)">
        <h2 className="min-w-0 flex-1 truncate font-medium">{t("wiki.tree.title")}</h2>
        <Button variant="ghost" size="icon-sm" asChild>
          <a
            href={apiUrl(`/spaces/${wiki.spaceId}/export`)}
            download
            aria-label={t("wiki.tree.export")}
            title={t("wiki.tree.export")}
          >
            <Download aria-hidden="true" />
          </a>
        </Button>
        {wiki.canWrite && (
          <IconButton edge="end" label={t("wiki.page.new")} onClick={() => setCreating(true)}>
            <Plus aria-hidden="true" />
          </IconButton>
        )}
      </div>
      <nav
        aria-label={t("wiki.tree.title")}
        className="min-h-0 flex-1 overflow-y-auto px-[calc(var(--gutter)-0.25rem)] pt-2 pb-6 *:[--gutter:0.25rem]"
      >
        {pages.isPending && <ListSkeleton rows={6} className="divide-y-0" />}
        {pages.isError && <ErrorState error={pages.error} onRetry={() => void pages.refetch()} />}
        {pages.data?.length === 0 && (
          <EmptyState
            title={t("wiki.tree.empty")}
            description={t("wiki.tree.emptyDescription")}
            action={
              wiki.canWrite ? (
                <Button variant="outline" onClick={() => setCreating(true)}>
                  {t("wiki.page.create")}
                </Button>
              ) : undefined
            }
          />
        )}
        {filtered && list.length > 0 && incomplete.length === 0 && (
          <p className="px-2 py-1.5 text-muted-foreground">{t("standards.filter.noPages")}</p>
        )}
        <DndContext
          sensors={sensors}
          collisionDetection={pointerWithin}
          onDragMove={(event) => setTarget(allowed(String(event.active.id), dropTarget(event)))}
          onDragCancel={() => setTarget(null)}
          onDragEnd={drop}
        >
          <ul className="grid grid-cols-1 gap-px">
            {tree.map((node) => (
              <TreeItem
                key={node.page.id}
                node={node}
                currentId={currentId}
                openByDefault={openByDefault}
                target={target}
              />
            ))}
          </ul>
        </DndContext>
      </nav>
      <div className="grid shrink-0 gap-2 border-t px-(--gutter) py-2">
        {wiki.standardsOn && (
          <TreeOption
            label={t("standards.filter.pages")}
            checked={onlyIncomplete}
            onChange={setOnlyIncomplete}
          />
        )}
        <TreeOption
          label={t("wiki.tree.showArchived")}
          checked={showArchived}
          onChange={setShowArchived}
        />
      </div>
      <NewPageDialog parentId={creating ? "" : null} onClose={() => setCreating(false)} />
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
  currentId?: string;
  openByDefault: Set<string>;
  target: Target | null;
}

function TreeItem({ node, currentId, openByDefault, target }: TreeItemProps) {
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
        {...drag.listeners}
        className={cn(
          "group relative flex h-8 items-center gap-1 rounded-md hover:bg-muted",
          !wiki.canWrite && "pr-1",
          page.id === currentId && "bg-muted font-medium",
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
            <ChevronRight aria-hidden="true" className={cn(open && "rotate-90")} />
          </Button>
        ) : (
          <span className="size-6 shrink-0" />
        )}
        <Link
          {...link(page.id)}
          draggable={false}
          title={page.title}
          aria-current={page.id === currentId ? "page" : undefined}
          className="flex h-full min-w-0 flex-1 items-center gap-1.5 rounded-md outline-none focus-visible:ring-2 focus-visible:ring-ring"
        >
          <PageIcon icon={page.icon} />
          <span className="truncate">{page.title}</span>
          {page.state === "draft" && <Mark>{t("wiki.state.draft")}</Mark>}
          {page.standard_missing.length > 0 && <IncompleteMark page={page} />}
          {page.archived_at !== null && (
            <IconMark icon={Archive} label={t("wiki.state.archived")} />
          )}
        </Link>
        {wiki.canWrite && (
          <PageActions
            page={page}
            current={page.id === currentId}
            className="opacity-0 focus-visible:opacity-100 group-hover:opacity-100 aria-expanded:opacity-100 pointer-coarse:opacity-100"
          />
        )}
      </div>
      {open && children.length > 0 && (
        <ul className="ml-3 grid grid-cols-1 gap-px border-l pl-1">
          {children.map((child) => (
            <TreeItem
              key={child.page.id}
              node={child}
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

/** It names what is missing. */
function IncompleteMark({ page }: { page: PageNode }) {
  const names = page.standard_missing.map((item) => missingName(item)).join(", ");
  return <IconMark icon={ListX} label={t("issues.mark.missing", { names })} />;
}

/** An icon only, because the row is narrow and the title needs the room. */
function IconMark({ icon: Icon, label }: { icon: LucideIcon; label: string }) {
  return (
    <span title={label} className="shrink-0 text-muted-foreground">
      <Icon aria-hidden="true" className="size-3.5" />
      <span className="sr-only">{label}</span>
    </span>
  );
}

function Mark({ children }: { children: string }) {
  return (
    <span className="shrink-0 rounded-md border px-1 font-normal text-muted-foreground text-xs">
      {children}
    </span>
  );
}
